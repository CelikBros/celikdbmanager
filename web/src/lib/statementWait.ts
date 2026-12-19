// A connection held by a statement of this page's own console.
//
// A sign-in may hold only so many connections to the database at once (the
// panel way: one by default, at most two; engine.OpenOptions.Connections). An
// open console holds one of them for as long as it is open. Work that needs a
// connection while all are in use waits for one up to 10 seconds on the
// program's side and is then refused with 409 connection_busy, whose details
// say what holds them: "console", "console_transaction" or "request"
// (internal/engine/budget.go). That is the rule and stays.
//
// While a statement of this page's own console runs on a connection, a read
// of the same connection refused so (details naming a console) is explained by
// that statement: the page knows it runs. Such a refusal is not shown where
// the read was asked (the tree, a table's rows, a description): the read waits
// on the page, and the connection is marked held; the workspace says once that
// the connection is busy with the statement, with the way to its console
// (app/Shell.tsx). While it is marked held, a further read of it waits on the
// page too, without being sent: it would only wait its 10 seconds and be
// refused. Nothing is sent by a timer, so nothing repeats while it runs.
//
// When no statement of this page runs on it any more (it ended, was stopped,
// or its console was closed), the reads that wait are sent again, the first
// alone, each through the connection's check (lib/guard.ts): a read that
// could sign in, let go after the connection went (its close known done, its
// sessions ended with it), is given up there as a request the page stopped,
// unsent and without the check, and so are the others after it (a read that
// says open_only goes as before: it never signs in). Until the first is answered
// the others (and any read asked meanwhile) keep
// waiting, so that the page's few requests under way at once (lib/api.ts,
// PANEL_IN_FLIGHT) stay free for the person's next step, such as closing the
// console. Answered, the others go. Refused again with a connection_busy no
// statement of this page explains (with one connection, an open console holds
// it after its statement ended, until it is closed), each waiting read is
// refused with that same answer, without being sent, and is shown where it was
// asked as what it is (lib/explain.ts, busyNext), as every such refusal is.
//
// Only reads wait so (deferrable): sending one again changes nothing. A
// change, a plan, a console's own requests and everything else is never held
// back or sent again here.
//
// A read a window waits on with its buttons disabled is sent with immediate()
// (lib/reach.ts): it does not wait here either, and is sent once, at once,
// and answers what the program answers. Such a window may be the way out of
// the very statement it would wait for (the running statements' stop window,
// screens/Activity.tsx), so it must never stay busy until that statement ends.
//
// A console this page may have made without knowing it: the making of a
// console of this connection got no answer, or the panel's door held it after
// it passed it on or without saying that it did not (lib/consoleSession.ts,
// ensure). Such a console, if it was made, holds the connection until its
// time without use is over, the connection is closed or the sign-in ends; the
// page does not know its id and cannot close it. The connection remembers
// the time of the latest such making (madeUnseen, by the page's clock) until
// the connection is known not open on the program (forgetUnseen,
// lib/openConn.ts: a close of it known done, by the person's close answered
// done, the question about a close of unknown outcome finding it not open, or
// this page's own best-effort close answered so; or an answer that said it is
// closed, changed or deleted elsewhere: its consoles ended with it; never on
// an open begun or failed, nor on a close not sent, not answered or refused),
// the page leaves, or no such console can exist any
// more: a console that runs nothing
// ends by itself after 10 minutes (internal/core/work/work.go, ConsoleIdle),
// so nothing is marked later than that and one minute of margin after the
// latest making; otherwise the sentence would be said, for the rest of the
// page's life, of what holds the connection now (another window's console,
// say). While it is remembered,
// a read of it refused with connection_busy naming a console and no console
// with an open transaction (such a console ran nothing, so it holds no
// transaction: a refusal naming one is another console's, and keeps its own
// advice), with no statement of this page running on it and no console of
// this page open or being made on it (seeConsoles, told by app/Shell.tsx), is
// marked (heldByUnseen), and so is the same refusal of an SQL tab's own making
// of a console (the session itself counts as being made then: no OTHER
// console of this page may be open or being made on it). Each is said with
// its own next step (lib/explain.ts): a session
// this page cannot see may hold the connection, and closing the connection
// and opening it again ends it, the close closing the connection for every
// window of the sign-in (internal/core/work/work.go, CloseConnection).
// Nothing waits or is sent again for it: the refusal is said where it was
// asked, as every such refusal is.

import { ApiError, connectionPath, type Client, type Method } from './api.ts';
import { isImmediate } from './reach.ts';
import { CONNECTION_READS as READS } from './routes.ts';

/** What a read that waited ends with once the page left: as a request the page stopped. */
function leftError(): DOMException {
  return new DOMException('The page left.', 'AbortError');
}

/** The words of a connection_busy that name a console (internal/engine/budget.go). */
const CONSOLE_DETAILS = ['console', 'console_transaction'];

/**
 * Whether a refusal may be a console this page made without knowing it: it
 * names a console, and no console with an open transaction (such a console
 * ran nothing; head of this file).
 */
function unseenMayHold(err: unknown): boolean {
  return err instanceof ApiError && err.status === 409 && err.code === 'connection_busy' && err.details.includes('console') && !err.details.includes('console_transaction');
}

/** Whether a request is a read of the connection that may wait for its statement and be sent again. */
export function deferrable(method: Method, path: string, connId: string): boolean {
  const base = connectionPath(connId, '/');
  if (!path.startsWith(base)) return false;
  const rest = path.slice(base.length);
  if (method === 'GET') return rest === 'activity';
  return method === 'POST' && READS.has(rest);
}

/** Whether an error is the program's connection_busy naming a console among what holds the connections. */
export function heldByConsole(err: unknown): boolean {
  return err instanceof ApiError && err.status === 409 && err.code === 'connection_busy' && err.details.some((d) => CONSOLE_DETAILS.includes(d));
}

/** The refusals marked as explained by a console this page may have made without knowing it (head of this file). */
const UNSEEN = new WeakSet<ApiError>();

/** A console that runs nothing ends by itself after this long (internal/core/work/work.go, ConsoleIdle). */
export const CONSOLE_IDLE_MS = 10 * 60 * 1000;

/** How long after the latest making of unknown outcome a refusal may still be marked: the console's idle time and one minute of margin. */
export const UNSEEN_FOR_MS = CONSOLE_IDLE_MS + 60 * 1000;

/** Whether a refusal was marked as explained by a console this page may have made without knowing it. */
export function heldByUnseen(err: unknown): boolean {
  return err instanceof ApiError && UNSEEN.has(err);
}

export interface StatementView {
  /** The keys (the console documents) whose statement runs on the connection now, in the order they began. */
  running: string[];
  /** A read was refused because of a running statement: reads wait on the page until none runs. */
  held: boolean;
  /** Reads waiting on the page. */
  waiting: number;
}

const NONE: StatementView = { running: [], held: false, waiting: 0 };

/** How a read that waited goes on: alone and first (probe), or with the others (go). */
type Turn = 'probe' | 'go';

interface Waiter {
  resolve: (turn: Turn) => void;
  reject: (err: unknown) => void;
}

/** The statements of this page's consoles on one connection, and the reads that wait for them. */
export class StatementWatch {
  private running: string[] = [];
  private held = false;
  /** One read that waited is under way alone; the others wait for its answer. */
  private probing = false;
  /** Counts the ends of statements: a read refused after one ended while it was under way is sent again. */
  private ends = 0;
  private waiters: Waiter[] = [];
  private view: StatementView = NONE;
  private readonly listeners = new Set<() => void>();
  private disposed = false;
  /** When the latest making of a console of this connection had an outcome that is not known (head of this file); null: none remembered. */
  private unseenAt: number | null = null;
  /** How many consoles of this page on the connection are open or being made (app/Shell.tsx). */
  private consoles: () => number = () => 0;
  private readonly now: () => number;

  /** now: the page's clock (tests move it). */
  constructor(now: () => number = Date.now) {
    this.now = now;
  }

  /**
   * A making of a console of this connection had an outcome that is not
   * known: its time is remembered until forgetUnseen, the page leaves, or
   * UNSEEN_FOR_MS after it; a later making moves that bound.
   */
  madeUnseen(): void {
    if (!this.disposed) this.unseenAt = this.now();
  }

  /** The connection is known not open on the program (lib/openConn.ts): what it held went with it. */
  forgetUnseen(): void {
    this.unseenAt = null;
  }

  /** A console this page may have made without knowing it may still hold the connection. */
  private mayHoldUnseen(): boolean {
    return this.unseenAt !== null && this.now() - this.unseenAt <= UNSEEN_FOR_MS;
  }

  /** Tells how to count the consoles of this page on the connection that are open or being made. */
  seeConsoles(consoles: () => number): void {
    this.consoles = consoles;
  }

  /**
   * Marks a refusal said where it was asked, when a console this page may have
   * made without knowing it explains it. After the page left nothing is
   * marked: dispose forgets the making's time, and madeUnseen keeps none after
   * it; the check of disposed here is a second guard. A statement of this page
   * running explains the refusal itself; only a read sent with immediate()
   * comes here while one runs (any other waits). own: the consoles of this
   * page the request itself counts for (1 for a console's making: the session
   * making it counts as being made), never counted as what holds it.
   */
  private said(err: unknown, own = 0): unknown {
    if (!this.disposed && this.mayHoldUnseen() && unseenMayHold(err) && this.running.length === 0 && this.consoles() <= own) UNSEEN.add(err as ApiError);
    return err;
  }

  get state(): StatementView {
    return this.view;
  }

  subscribe = (listener: () => void): (() => void) => {
    this.listeners.add(listener);
    return () => this.listeners.delete(listener);
  };

  private changed(): void {
    const next: StatementView = { running: [...this.running], held: this.held && this.running.length > 0, waiting: this.waiters.length };
    const v = this.view;
    if (v.held === next.held && v.waiting === next.waiting && v.running.length === next.running.length && v.running.every((k, i) => k === next.running[i])) return;
    this.view = next;
    for (const l of this.listeners) l();
  }

  /** A console's statement began (running) or ended (not running) on the connection. */
  mark(key: string, running: boolean): void {
    if (this.disposed) return;
    const had = this.running.includes(key);
    if (running && !had) this.running.push(key);
    if (!running && had) {
      this.running = this.running.filter((k) => k !== key);
      this.ends++;
      if (this.running.length === 0) this.release();
    }
    this.changed();
  }

  /** No statement of this page runs any more: the first read that waits goes alone. */
  private release(): void {
    this.held = false;
    if (this.probing) return;
    const first = this.waiters.shift();
    if (!first) return;
    this.probing = true;
    first.resolve('probe');
  }

  /** The read that went alone was answered: the others go, or, refused as it was, are refused with it. */
  private settle(refusal: unknown): void {
    this.probing = false;
    const rest = this.waiters;
    this.waiters = [];
    for (const w of rest) {
      if (refusal === null) w.resolve('go');
      else w.reject(refusal);
    }
    this.changed();
  }

  /** Waits on the page for its turn (or the page leaving, or the read being stopped). */
  private waitTurn(signal?: AbortSignal): Promise<Turn> {
    if (signal?.aborted) return Promise.reject(new DOMException('The request was stopped.', 'AbortError'));
    return new Promise<Turn>((resolve, reject) => {
      const stop = () => {
        this.waiters = this.waiters.filter((w) => w !== waiter);
        this.changed();
        reject(new DOMException('The request was stopped.', 'AbortError'));
      };
      const waiter: Waiter = {
        resolve: (turn) => {
          signal?.removeEventListener('abort', stop);
          resolve(turn);
        },
        reject: (err) => {
          signal?.removeEventListener('abort', stop);
          reject(err);
        },
      };
      signal?.addEventListener('abort', stop, { once: true });
      this.waiters.push(waiter);
      this.changed();
    });
  }

  /**
   * The page leaves: nothing waits any more, and what waited is given up as a
   * request the page stopped (AbortError), never sent: no screen is there to
   * take its answer. So is a read let go just before (a statement ended as
   * the page left, app/Shell.tsx closing the consoles first) whose turn
   * resumes after this, and a read refused as busy after it: that read ends
   * as given up too, not with the refusal, which no screen is there to take.
   * Only the page leaving disposes; a close of the connection does not, and
   * is not changed by this.
   */
  dispose(): void {
    this.disposed = true;
    this.unseenAt = null;
    this.running = [];
    this.held = false;
    this.probing = false;
    const all = this.waiters;
    this.waiters = [];
    for (const w of all) w.reject(leftError());
    this.view = NONE;
    this.listeners.clear();
  }

  /**
   * A client for the connection's work: inner itself, except that a read of
   * the connection (deferrable) waits for this page's running statement as
   * the head of this file says.
   */
  client(inner: Client, connId: string): Client {
    const wrapped = Object.create(inner) as Client;
    wrapped.request = async <T>(method: Method, path: string, body?: unknown, signal?: AbortSignal): Promise<T> => {
      if (!deferrable(method, path, connId)) {
        if (!(method === 'POST' && path === connectionPath(connId, '/consoles'))) return inner.request<T>(method, path, body, signal);
        // An SQL tab's making of a console: never held or sent again, but its refusal is marked as a read's is.
        try {
          return await inner.request<T>(method, path, body, signal);
        } catch (err) {
          throw this.said(err, 1);
        }
      }
      if (isImmediate(signal)) {
        try {
          return await inner.request<T>(method, path, body, signal);
        } catch (err) {
          throw this.said(err);
        }
      }
      let probe = false;
      for (;;) {
        if (!probe && !this.disposed && ((this.held && this.running.length > 0) || this.probing)) {
          probe = (await this.waitTurn(signal)) === 'probe';
          // Let go before the page left (a statement ended first), resumed after: given up, never sent.
          if (this.disposed) throw leftError();
          continue;
        }
        const endsBefore = this.ends;
        let out: T;
        try {
          out = await inner.request<T>(method, path, body, signal);
        } catch (err) {
          // Refused as busy after the page left: it ends as given up (a request the page stopped), not with the refusal, which no screen is there to take.
          if (this.disposed && heldByConsole(err)) throw leftError();
          if (!this.disposed && heldByConsole(err)) {
            if (this.running.length > 0) {
              // A statement of this page runs: the read waits for it, and so does every later read.
              if (probe) this.probing = false;
              probe = false;
              this.held = true;
              this.changed();
              continue;
            }
            // A statement ended while this read was under way: it goes again.
            if (this.ends !== endsBefore) continue;
          }
          // Refused as what it is. The reads that waited behind this one are
          // refused with it when it is the same refusal; any other answer
          // says nothing of them, and they go.
          if (probe) this.settle(!this.disposed && heldByConsole(err) ? this.said(err) : null);
          throw this.said(err);
        }
        if (probe) this.settle(null);
        return out;
      }
    };
    return wrapped;
  }
}
