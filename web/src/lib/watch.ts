// The signed-in page's watch over its own sign-in, without the screen
// (app/session.ts gives it to React):
//
//   - the person's own pointer, key and touch events are reported through
//     POST /presence, at most once a minute (presence.ts). The time of the
//     last report is kept in the page's session storage, so that a reload
//     does not make the person wait a minute for the next report while the
//     limit runs on; a reload itself reports nothing;
//   - GET /state is read every STATE_MS (more often near the limit) to learn
//     how long the sign-in has left; reading it extends nothing (routes.go,
//     state). When two readings in a row get no answer, the page covers what
//     it shows with "The program is not answering" (onUnreachable(true)), so
//     that no data stays readable behind it; the cover goes when a reading
//     answers again with the sign-in still on (onUnreachable(false));
//   - the page keeps the deadline on its own clock (idle.ts). When that
//     deadline has passed by END_MARGIN_MS and the program does not confirm
//     the sign-in at once (it does not answer within CHECK_MS, or answers that
//     the sign-in has ended), the page ends it itself: it forgets its key and
//     the screens go back to the sign-in screen, saying why. An open window
//     never keeps showing data after the limit because the program stopped
//     answering;
//   - when the sign-in is found ended (by the state, or by any request that
//     answers sign_in_required), the same happens.
//
// Nothing here sends a presence report by itself: only a person's event does.

import { ApiError, NO_ANSWER, type Client } from './api.ts';
import { IdleClock, type EndReason } from './idle.ts';
import { listenForPerson, PresenceReporter } from './presence.ts';
import type { State } from './wire.ts';

/** The session-storage entry that keeps the time of the last presence report. */
export const PRESENCE_STORAGE = 'cdm.presence';
/** How long past its deadline the page lets a sign-in run before it checks and ends it. */
export const END_MARGIN_MS = 10_000;
/** How long a state reading may take before the program counts as not answering. */
export const CHECK_MS = 5_000;
/** How often the page looks at its own clock (also the warning's countdown). */
export const TICK_MS = 1_000;
/** How often the state is read at the most. */
export const STATE_MS = 10_000;
/** After this many readings in a row without an answer, the page covers what it shows. */
export const MISSES_TO_COVER = 2;

export interface Timers {
  now: () => number;
  setTimeout: (fn: () => void, ms: number) => unknown;
  clearTimeout: (handle: unknown) => void;
  setInterval: (fn: () => void, ms: number) => unknown;
  clearInterval: (handle: unknown) => void;
}

export type WatchClient = Pick<Client, 'get' | 'post' | 'forgetKey' | 'onSignInEnded'>;
export type WatchStorage = Pick<Storage, 'getItem' | 'setItem' | 'removeItem'> | null;

export interface WatchOptions {
  client: WatchClient;
  timers: Timers;
  /** Where the person's events are heard (the window). */
  target: EventTarget;
  storage: WatchStorage;
  onEnded: (reason: EndReason, limitMinutes: number | null) => void;
  /** Milliseconds left when the page should warn; null when it should not. */
  onWarn: (left: number | null) => void;
  /** true: the program did not answer twice in a row; false: it answers again. */
  onUnreachable?: (unreachable: boolean) => void;
  /** The idle limit in minutes as the program's answers show it; null before the first answer. */
  onLimit?: (minutes: number | null) => void;
}

type Reading = { kind: 'alive'; remaining: number } | { kind: 'gone' } | { kind: 'no_answer' } | { kind: 'failed' };

export class SessionWatcher {
  private readonly o: WatchOptions;
  private readonly clock = new IdleClock();
  private reporter: PresenceReporter | null = null;
  private running = false;
  private poll: unknown = null;
  private tick: unknown = null;
  private checking = false;
  private misses = 0;
  private covered = false;
  private readonly undo: Array<() => void> = [];
  private readonly reads = new Set<AbortController>();

  constructor(options: WatchOptions) {
    this.o = options;
  }

  /** Starts watching. fresh: the sign-in began just now (not a reload of a signed-in page). */
  start(fresh: boolean): void {
    if (this.running) return;
    this.running = true;
    const now = this.o.timers.now();
    const reporter = new PresenceReporter(() => this.report(), this.o.timers.now);
    if (fresh) {
      // The sign-in itself started the limit, as a report would.
      this.keep(now);
      reporter.started(now);
    } else {
      // A reload: the last report before it, if the page kept it. Without
      // it, the person's first event reports at once.
      reporter.started(this.kept() ?? 0);
    }
    this.reporter = reporter;
    this.undo.push(listenForPerson(this.o.target, reporter));
    this.undo.push(this.o.client.onSignInEnded(() => this.end(this.clock.reason(this.o.timers.now()))));
    this.tick = this.o.timers.setInterval(() => void this.onTick(), TICK_MS);
    void this.readState();
  }

  /** Stops watching without ending anything (the page left the signed-in screens). */
  stop(): void {
    if (!this.running) return;
    this.running = false;
    this.reporter?.stop();
    for (const u of this.undo.splice(0)) u();
    if (this.poll !== null) this.o.timers.clearTimeout(this.poll);
    if (this.tick !== null) this.o.timers.clearInterval(this.tick);
    this.poll = null;
    this.tick = null;
    for (const r of this.reads) r.abort();
    this.reads.clear();
    this.clock.reset();
    this.o.onWarn(null);
    this.misses = 0;
    this.setCovered(false);
  }

  private setCovered(covered: boolean): void {
    if (this.covered === covered) return;
    this.covered = covered;
    this.o.onUnreachable?.(covered);
  }

  /** Counts readings without an answer; one that answers ends the count. */
  private counted(r: Reading): void {
    if (r.kind === 'no_answer') {
      this.misses += 1;
      if (this.misses >= MISSES_TO_COVER) this.setCovered(true);
    } else if (r.kind === 'alive') {
      this.misses = 0;
      this.setCovered(false);
    }
  }

  private kept(): number | null {
    try {
      const v = Number(this.o.storage?.getItem(PRESENCE_STORAGE) ?? '');
      return Number.isFinite(v) && v > 0 ? v : null;
    } catch {
      return null;
    }
  }

  private keep(at: number): void {
    try {
      this.o.storage?.setItem(PRESENCE_STORAGE, String(at));
    } catch {
      // Not kept: after a reload the first event reports at once.
    }
  }

  private async report(): Promise<void> {
    const at = this.o.timers.now();
    this.keep(at);
    await this.o.client.post('/api/v1/presence');
    if (!this.running) return;
    // The report restarted the limit: read the new remaining time.
    this.clock.restarted(at);
    void this.readState();
  }

  /** One reading of the state, given at most CHECK_MS. */
  private async read(): Promise<Reading> {
    const controller = new AbortController();
    this.reads.add(controller);
    const timer = this.o.timers.setTimeout(() => controller.abort(), CHECK_MS);
    try {
      const state = await this.o.client.get<State>('/api/v1/state', controller.signal);
      return state.signed_in ? { kind: 'alive', remaining: state.idle_remaining_seconds } : { kind: 'gone' };
    } catch (err) {
      if (controller.signal.aborted) return { kind: 'no_answer' };
      if (err instanceof ApiError && err.code === NO_ANSWER) return { kind: 'no_answer' };
      return { kind: 'failed' };
    } finally {
      this.o.timers.clearTimeout(timer);
      this.reads.delete(controller);
    }
  }

  private async readState(): Promise<void> {
    if (!this.running) return;
    if (this.poll !== null) this.o.timers.clearTimeout(this.poll);
    this.poll = null;
    const r = await this.read();
    if (!this.running) return;
    if (r.kind === 'gone') {
      this.end(this.clock.reason(this.o.timers.now()));
      return;
    }
    this.counted(r);
    if (r.kind === 'alive') {
      this.clock.observe(r.remaining, this.o.timers.now());
      this.o.onLimit?.(this.clock.limitMinutes());
    }
    // A failed reading: the next one, or the page's own clock, decides.
    if (this.poll !== null) this.o.timers.clearTimeout(this.poll);
    this.poll = this.o.timers.setTimeout(() => void this.readState(), Math.min(STATE_MS, this.clock.nextPoll(this.o.timers.now())));
  }

  private async onTick(): Promise<void> {
    if (!this.running) return;
    const now = this.o.timers.now();
    const ends = this.clock.ends();
    if (ends !== null && now >= ends + END_MARGIN_MS && !this.checking) {
      // The limit passed on the page's own clock (also after the computer
      // slept): the program has the last word if it answers at once.
      this.checking = true;
      const r = await this.read();
      this.checking = false;
      if (!this.running) return;
      this.counted(r);
      if (r.kind === 'alive') {
        this.clock.observe(r.remaining, this.o.timers.now());
      } else {
        this.end(r.kind === 'gone' ? 'idle' : r.kind === 'no_answer' ? 'no_answer' : 'ended');
        return;
      }
    }
    const at = this.o.timers.now();
    this.o.onWarn(this.clock.shouldWarn(at) ? this.clock.remaining(at) : null);
  }

  /** The sign-in is over: forget the key and say why. */
  private end(reason: EndReason): void {
    if (!this.running) return;
    const minutes = this.clock.limitMinutes();
    this.stop();
    this.o.client.forgetKey();
    forgetPresence(this.o.storage);
    this.o.onEnded(reason, minutes);
  }
}

/** Forgets the time of the last report (sign-out, end of the sign-in). */
export function forgetPresence(storage: WatchStorage): void {
  try {
    storage?.removeItem(PRESENCE_STORAGE);
  } catch {
    // Nothing to forget.
  }
}

/** The browser's own clock and timers. */
export function browserTimers(): Timers {
  return {
    now: () => Date.now(),
    setTimeout: (fn, ms) => window.setTimeout(fn, ms),
    clearTimeout: (h) => window.clearTimeout(h as number),
    setInterval: (fn, ms) => window.setInterval(fn, ms),
    clearInterval: (h) => window.clearInterval(h as number),
  };
}

/** The page's session storage, kept apart per tab and origin; null when refused. */
export function sessionStore(): WatchStorage {
  try {
    return window.sessionStorage;
  } catch {
    return null;
  }
}
