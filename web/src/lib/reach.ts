// The page while its requests get no answer at all: the program, or the
// panel's door in front of it, does not answer at the network level (a
// refused or dropped connection). Such a request says nothing of why: the
// program may have ended, the network may be broken, the door may have closed
// its port. The page says only what it knows (app/App.tsx shows one notice for
// the whole page, in the place of the door's "cannot pass this on" notice).
//
//   - A request of the screens that gets no answer marks the page unreached
//     (Client.onMiss). An answer to a request sent after that, whatever its
//     status, marks it reached again (Client.onAnswer; reachAfter); so does an
//     answer to the page's own question (ask). A request sent before the miss
//     and answered after it proves nothing of afterwards, as with the door's
//     hold (lib/door.ts, heldAfter).
//   - While unreached, the page asks by itself whether anything answers, one
//     question at a time, after growing pauses (PAUSES_MS: 2, 4, 8, 16, 32
//     seconds, then once a minute), never faster, and only until the page
//     leaves the signed-in screens: the sign-in's own end bounds it (the
//     stand-alone watch, lib/watch.ts; the door's clock, lib/doorClock.ts).
//     The question is a request that extends no sign-in: the program's state
//     (GET /api/v1/state, routes.go: reading it extends nothing) in the
//     stand-alone way, the door's state (GET /.celikpanel/state, "never use")
//     in the panel way. Try again asks at once, without shortening the pauses.
//   - Reads the screens show by themselves (lib/routes.ts, waitsForAnswer)
//     wait on the page while it is unreached, unsent, and so does a read that
//     got no answer: nothing is said in each place, the place shows that it
//     is reading, and the page's notice says why. Once the page is reached
//     again they are sent, each the same read once however often it was
//     asked meanwhile (a list that refreshes by itself asks the same read
//     again and again), and answer as they answer. Sending a read again
//     changes nothing and extends no sign-in. This is the pattern of
//     lib/statementWait.ts (reads wait; nothing else does).
//   - Anything else asked while unreached is not sent at all: it fails at once
//     with the page's own NOT_SENT, said in place (nothing was done). It is
//     never held and sent later by itself: a change runs only while the
//     person is shown that it runs. A change that was sent and got no answer
//     fails with NO_ANSWER and what it may have done (ApiError.unanswered),
//     and the screens say that it may or may not have run, never that it
//     failed or was done.
//   - A read a window waits on with its buttons disabled is sent with
//     immediate(): it is treated as anything else, so that no window stays
//     stuck while the program does not answer.

import { ApiError, NO_ANSWER, NOT_SENT, type Client, type Method } from './api.ts';
import { readDoor, type DoorWords } from './door.ts';
import { waitsForAnswer } from './routes.ts';
import type { Timers } from './watch.ts';

/** The pauses before the page's own questions, one after another; the last repeats. */
export const PAUSES_MS = [2_000, 4_000, 8_000, 16_000, 32_000, 60_000] as const;

/** The pause before the page's question after tries questions without an answer. */
export function pauseAfter(tries: number): number {
  return PAUSES_MS[Math.min(Math.max(0, tries), PAUSES_MS.length - 1)]!;
}

/**
 * The mark after one event: after is how many requests had been sent when the
 * last one got no answer (null: the page is reached). A miss sets it; an
 * answer to a request sent after it clears it.
 */
export function reachAfter(after: number | null, kind: 'miss' | 'answer', sent: number, sentSoFar: number): number | null {
  if (kind === 'miss') return Math.max(after ?? 0, sentSoFar);
  return after !== null && sent > after ? null : after;
}

/** Whether an error says that a request got no answer, or was not sent for want of one. */
export function noAnswer(err: unknown): err is ApiError {
  return err instanceof ApiError && err.status === 0 && (err.code === NO_ANSWER || err.code === NOT_SENT);
}

/** How long the stand-alone way's question may take before it counts as no answer. */
export const ASK_LIMIT_MS = 5_000;

/**
 * The stand-alone way's question: the program's state, GET /api/v1/state. It
 * needs no sign-in and extends none (internal/core/httpapi/server.go: only
 * the presence report does). Any answer counts; none within ASK_LIMIT_MS does not.
 */
export function programQuestion(client: Pick<Client, 'get'>, timers: Pick<Timers, 'setTimeout' | 'clearTimeout'>): () => Promise<boolean> {
  return async () => {
    const stop = new AbortController();
    const late = timers.setTimeout(() => stop.abort(), ASK_LIMIT_MS);
    try {
      await client.get('/api/v1/state', stop.signal);
      return true;
    } catch (err) {
      return err instanceof ApiError && err.status !== 0;
    } finally {
      timers.clearTimeout(late);
    }
  };
}

/**
 * The panel way's question: the door's state, GET /.celikpanel/state, which
 * the door documents as "never use": it restarts no clock (docs/DRIVER-MODEL.md,
 * the panel way). A raw read, with its own time limit (Client.raw). Its
 * answer is read as the door's everywhere else: a marked refusal leaves, a
 * hold is said.
 */
export function doorQuestion(client: Pick<Client, 'raw'>, on: { leave: (to: string) => void; hold: (words: DoorWords | null) => void }): () => Promise<boolean> {
  return async () => {
    const a = await client.raw('GET', '/.celikpanel/state');
    if (a.status === 0) return false;
    const d = readDoor(a.status, a.marked, a.retryAfter, a.data);
    if (d.kind === 'leave') on.leave(d.to);
    else if (d.kind === 'hold') on.hold(d.words);
    return true;
  };
}

const immediates = new WeakSet<AbortSignal>();

/**
 * A signal for a read that must not wait while the page is unreached (a read a
 * window waits on with its buttons disabled): refused at once instead.
 */
export function immediate(signal?: AbortSignal): AbortSignal {
  const s = signal ?? new AbortController().signal;
  immediates.add(s);
  return s;
}

/** Whether a signal was marked by immediate(): its read waits nowhere on the page (here, nor lib/statementWait.ts). */
export function isImmediate(signal?: AbortSignal): boolean {
  return signal !== undefined && immediates.has(signal);
}

export interface ReachView {
  /** A request got no answer, and no request sent after it has been answered since. */
  unreached: boolean;
  /** The page's own question is under way. */
  asking: boolean;
  /** When the page's last question got no answer (by timers.now()); null when none did since the page was last reached. */
  lastMissed: number | null;
  /** Different reads waiting on the page. */
  waiting: number;
}

const REACHED: ReachView = { unreached: false, asking: false, lastMissed: null, waiting: 0 };

export interface ReachOptions {
  timers: Pick<Timers, 'now' | 'setTimeout' | 'clearTimeout'>;
  /**
   * One question whether anything answers: true when an answer came, whatever
   * it was. It must extend no sign-in.
   */
  ask: () => Promise<boolean>;
}

interface Caller {
  resolve: (value: unknown) => void;
  reject: (err: unknown) => void;
}

/** One read waiting on the page, and everyone waiting for it. */
interface Entry {
  send: () => Promise<unknown>;
  callers: Set<Caller>;
  going: boolean;
}

export class Reach {
  private readonly source: Pick<Client, 'onAnswer' | 'onMiss'>;
  private readonly o: ReachOptions;
  private running = false;
  private after: number | null = null;
  /** The most requests the client had sent at any event heard. */
  private seen = 0;
  private tries = 0;
  private timer: unknown = null;
  private asking = false;
  private lastMissed: number | null = null;
  private readonly entries = new Map<string, Entry>();
  private undo: Array<() => void> = [];
  private view: ReachView = REACHED;
  private readonly listeners = new Set<() => void>();

  constructor(client: Pick<Client, 'onAnswer' | 'onMiss'>, options: ReachOptions) {
    this.source = client;
    this.o = options;
  }

  get state(): ReachView {
    return this.view;
  }

  subscribe = (listener: () => void): (() => void) => {
    this.listeners.add(listener);
    return () => this.listeners.delete(listener);
  };

  private changed(): void {
    const next: ReachView = { unreached: this.after !== null, asking: this.asking, lastMissed: this.lastMissed, waiting: this.entries.size };
    const v = this.view;
    if (v.unreached === next.unreached && v.asking === next.asking && v.lastMissed === next.lastMissed && v.waiting === next.waiting) return;
    this.view = next;
    for (const l of this.listeners) l();
  }

  /** The signed-in screens show: misses and answers are heard from now on. */
  start(): void {
    if (this.running) return;
    this.running = true;
    this.undo.push(this.source.onMiss((sent, sentSoFar) => this.heard('miss', sent, sentSoFar)));
    this.undo.push(this.source.onAnswer((_reading, sent, sentSoFar) => this.heard('answer', sent, sentSoFar)));
  }

  /** The page left the signed-in screens: nothing is asked any more, and what waited is stopped. */
  stop(): void {
    if (!this.running) return;
    this.running = false;
    for (const u of this.undo.splice(0)) u();
    if (this.timer !== null) this.o.timers.clearTimeout(this.timer);
    this.timer = null;
    this.after = null;
    this.tries = 0;
    this.lastMissed = null;
    const all = [...this.entries.values()];
    this.entries.clear();
    for (const e of all) for (const c of e.callers) c.reject(new DOMException('The request was stopped.', 'AbortError'));
    this.changed();
  }

  private heard(kind: 'miss' | 'answer', sent: number, sentSoFar: number): void {
    if (!this.running) return;
    const was = this.after !== null;
    this.seen = Math.max(this.seen, sentSoFar);
    this.after = reachAfter(this.after, kind, sent, sentSoFar);
    if (!was && this.after !== null) this.schedule();
    if (was && this.after === null) this.reached();
    this.changed();
  }

  private reached(): void {
    this.after = null;
    this.tries = 0;
    this.lastMissed = null;
    if (this.timer !== null) this.o.timers.clearTimeout(this.timer);
    this.timer = null;
    this.release();
  }

  private schedule(): void {
    if (!this.running || this.after === null || this.asking || this.timer !== null) return;
    this.timer = this.o.timers.setTimeout(() => {
      this.timer = null;
      void this.probe();
    }, pauseAfter(this.tries));
  }

  /** Try again: the page asks now (unless it is asking already); the pauses after it go on growing. */
  async askNow(): Promise<void> {
    if (!this.running || this.after === null || this.asking) return;
    if (this.timer !== null) this.o.timers.clearTimeout(this.timer);
    this.timer = null;
    await this.probe();
  }

  private async probe(): Promise<void> {
    if (!this.running || this.after === null || this.asking) return;
    this.asking = true;
    this.changed();
    let answered = false;
    try {
      answered = await this.o.ask();
    } catch {
      answered = false;
    }
    this.asking = false;
    if (!this.running) return;
    if (answered) {
      if (this.after !== null) this.reached();
    } else if (this.after !== null) {
      this.tries += 1;
      this.lastMissed = this.o.timers.now();
      this.schedule();
    }
    this.changed();
  }

  /** The reads that waited go: each once, whoever asked it. */
  private release(): void {
    for (const [key, e] of [...this.entries]) {
      if (e.going) continue;
      e.going = true;
      e.send().then(
        (value) => {
          this.entries.delete(key);
          for (const c of e.callers) c.resolve(value);
          this.changed();
        },
        (err: unknown) => {
          if (this.running && noAnswer(err) && this.entries.get(key) === e) {
            // No answer again: it waits for the next answer.
            e.going = false;
            this.unheard();
            this.changed();
            return;
          }
          if (this.entries.get(key) === e) this.entries.delete(key);
          for (const c of e.callers) c.reject(err);
          this.changed();
        },
      );
    }
  }

  /**
   * A read got no answer while the page counted itself reached (a miss it did
   * not hear): it counts itself unreached from now on, rather than send the
   * read again at once.
   */
  private unheard(): void {
    if (this.after !== null) return;
    this.after = this.seen;
    this.schedule();
  }

  /** Waits on the page for the read keyed key to be answered once the page is reached. */
  private wait<T>(key: string, send: () => Promise<unknown>, signal?: AbortSignal): Promise<T> {
    if (signal?.aborted) return Promise.reject(new DOMException('The request was stopped.', 'AbortError'));
    let e = this.entries.get(key);
    if (!e) {
      e = { send, callers: new Set(), going: false };
      this.entries.set(key, e);
    }
    const entry = e;
    const out = new Promise<T>((resolve, reject) => {
      const caller: Caller = {
        resolve: (v) => {
          signal?.removeEventListener('abort', stop);
          resolve(v as T);
        },
        reject: (err) => {
          signal?.removeEventListener('abort', stop);
          reject(err);
        },
      };
      const stop = () => {
        entry.callers.delete(caller);
        if (entry.callers.size === 0 && !entry.going && this.entries.get(key) === entry) this.entries.delete(key);
        this.changed();
        reject(new DOMException('The request was stopped.', 'AbortError'));
      };
      signal?.addEventListener('abort', stop, { once: true });
      entry.callers.add(caller);
    });
    this.changed();
    return out;
  }

  /** A client for the screens: inner itself, except as the head of this file says while the page is unreached. */
  client(inner: Client): Client {
    const wrapped = Object.create(inner) as Client;
    wrapped.request = async <T>(method: Method, path: string, body?: unknown, signal?: AbortSignal): Promise<T> => {
      if (!this.running) return inner.request<T>(method, path, body, signal);
      const waits = waitsForAnswer(method, path) && !isImmediate(signal);
      if (!waits) {
        if (this.after !== null) throw new ApiError(0, { code: NOT_SENT, message: '' });
        return inner.request<T>(method, path, body, signal);
      }
      const key = `${method} ${path} ${body === undefined ? '' : JSON.stringify(body)}`;
      const send = () => inner.request<unknown>(method, path, body);
      if (this.after !== null) return this.wait<T>(key, send, signal);
      try {
        return await inner.request<T>(method, path, body, signal);
      } catch (err) {
        if (!this.running || !noAnswer(err) || signal?.aborted) throw err;
        this.unheard();
        return this.wait<T>(key, send, signal);
      }
    };
    // A file sent and a file fetched never wait and are never sent again by
    // themselves: while the page is unreached they are not sent at all.
    wrapped.upload = <T>(path: string, body: Blob, progress: (sent: number, total: number) => void, signal: AbortSignal): Promise<T> => {
      if (this.running && this.after !== null) return Promise.reject(new ApiError(0, { code: NOT_SENT, message: '' }));
      return inner.upload<T>(path, body, progress, signal);
    };
    wrapped.download = (path: string, signal?: AbortSignal) => {
      if (this.running && this.after !== null) return Promise.reject(new ApiError(0, { code: NOT_SENT, message: '' }));
      return inner.download(path, signal);
    };
    return wrapped;
  }
}
