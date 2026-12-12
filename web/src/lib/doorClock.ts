// The panel way's one clock: the door's. The time left comes only from the
// door's JSON ({"idle_seconds_left", "idle_minutes", "life_seconds_left"},
// POST /.celikpanel/start, GET /.celikpanel/state and POST
// /.celikpanel/activity), counted down on the page's own steady clock. The
// same object names the panel user ("panel_user", readPanelUser). The program's state is never read for it, and its
// presence route is never called.
//
//   - After the person's input (the events the presence report listens to,
//     presence.ts, also input that causes only requests to the program):
//     POST /.celikpanel/activity, at most once a minute, and at once while
//     the warning shows; never a second one while one is under way, and never
//     more than ACTIVITY_MAX in any minute (the door answers a window's
//     eleventh report of a minute 429). The page's own reads and timers never
//     cause it. A failed activity call is ignored and never shown.
//   - Two minutes before the door's idle end: GET /.celikpanel/state again;
//     if it still says so, the warning shows. A state read that fails shows
//     the warning from the page's own count. The activity call's answer takes
//     the warning away.
//   - At zero, with no request of the screens under way: GET
//     /.celikpanel/state once. A marked refusal is followed (lib/door.ts, by
//     the caller's read: the page leaves). A state that gives time again goes
//     on. No answer, or no time left: the page ends the window itself
//     (onZero), so that it never keeps showing data past the door's end. It
//     says why only when the door's own state says so: its idle time or its
//     life ran out (endCause); otherwise the cause is unknown to the page.
//   - Past the page's own zero by END_GRACE_MS, the page ends the window
//     itself whatever is under way: a request of the screens that has not
//     ended, or a state read that has not answered. No read and no request
//     keeps the workspace and its data on the screen longer than that (every
//     read has its own time limit as well: RAW_LIMIT_MS, lib/api.ts).
//   - life_seconds_left is kept and counted, and at zero treated as the idle
//     end's zero. The warning says which end comes next (WarnKind): input
//     keeps a window open only against its idle end, never against its life.

import { listenForPerson, type PersonEvent } from './presence.ts';
import type { Timers } from './watch.ts';

export interface DoorClockAnswer {
  idle_seconds_left: number;
  idle_minutes: number;
  life_seconds_left: number;
}

/** The door's clock answer, taken only when whole. */
export function readClock(v: unknown): DoorClockAnswer | null {
  if (!v || typeof v !== 'object' || Array.isArray(v)) return null;
  const c = v as Record<string, unknown>;
  const n = (x: unknown): x is number => typeof x === 'number' && Number.isFinite(x) && x >= 0;
  if (!n(c.idle_seconds_left) || !n(c.idle_minutes) || !n(c.life_seconds_left)) return null;
  return { idle_seconds_left: c.idle_seconds_left, idle_minutes: Math.floor(c.idle_minutes), life_seconds_left: c.life_seconds_left };
}

/** The longest panel user's name the page shows. */
const PANEL_USER_MAX = 256;

/** The panel user the door's state object names ("panel_user"), shown as text; null when it names none. */
export function readPanelUser(v: unknown): string | null {
  if (!v || typeof v !== 'object' || Array.isArray(v)) return null;
  const u = (v as Record<string, unknown>).panel_user;
  return typeof u === 'string' && u.trim() !== '' && u.length <= PANEL_USER_MAX ? u : null;
}

/** What a read of the door's clock gave: the clock; nothing usable; or a refusal the caller followed. */
export type ClockRead = { kind: 'clock'; clock: DoorClockAnswer } | { kind: 'failed' } | { kind: 'followed' };

/** Which of the window's two ends comes next: its idle end (input moves it) or its life (nothing moves it). */
export type WarnKind = 'idle' | 'life';

/**
 * Why a window is over, as far as the page knows: the door's own state says
 * its life or its idle time ran out; anything else (no answer, a hold, an
 * answer that is not the door's clock, time still left) is a cause the page
 * does not know.
 */
export type EndCause = 'idle' | 'life' | 'unknown';

/**
 * What the screens' own end page says (screens/PanelOut.tsx): closed for
 * want of use, closed at its time limit, or only that the window's sign-in
 * is over.
 */
export type PanelEndReason = 'idle' | 'life' | 'ended';

/** The end page's reason for a cause: a cause the page does not know is said as no cause. */
export function endReason(cause: EndCause): PanelEndReason {
  return cause === 'unknown' ? 'ended' : cause;
}

/** The cause a state read gives; null when the read was a refusal the caller followed (the door's page shows). */
export function endCause(r: ClockRead): EndCause | null {
  if (r.kind === 'followed') return null;
  if (r.kind !== 'clock') return 'unknown';
  if (r.clock.life_seconds_left <= 0) return 'life';
  if (r.clock.idle_seconds_left <= 0) return 'idle';
  return 'unknown';
}

/** How long before the end the warning shows. */
export const WARN_MS = 120_000;

/**
 * The warning's sentence: about the life (no input keeps the window open;
 * lifeMinutes is the whole minutes it says) or about the idle end (input keeps
 * it open; lifeMinutes null).
 */
export function warningText(lifeMinutes: number | null): { key: 'panel.life.warning'; minutes: number } | { key: 'idle.warning' } {
  return lifeMinutes !== null ? { key: 'panel.life.warning', minutes: lifeMinutes } : { key: 'idle.warning' };
}

/** The whole minutes a warning with left milliseconds says: at least one, never fewer than are left. */
export function warnMinutes(left: number): number {
  return Math.max(1, Math.ceil(left / 60_000));
}
/** The shortest gap between two activity calls while no warning shows. */
export const ACTIVITY_GAP_MS = 60_000;
/** The most activity calls in any 60 seconds, whatever shows (the door takes ten). */
export const ACTIVITY_MAX = 5;
const ACTIVITY_WINDOW_MS = 60_000;
/** How often the page looks at its own clock (also the warning's countdown). */
export const CLOCK_TICK_MS = 1_000;
/**
 * How long past its own zero the page waits at the most for a request of the
 * screens to end or for the state read to answer; then it ends the window
 * itself, whatever is under way.
 */
export const END_GRACE_MS = 30_000;

export interface DoorClockOptions {
  timers: Timers;
  /** Where the person's events are heard (the window). */
  target: EventTarget;
  /** GET /.celikpanel/state: never use. */
  readState: () => Promise<ClockRead>;
  /** POST /.celikpanel/activity: use. */
  sendActivity: () => Promise<ClockRead>;
  /** Whether a request of the screens is under way. */
  busy: () => boolean;
  /** Milliseconds left while the warning shows, and which end comes; null when it does not show. */
  onWarn: (left: number | null, kind: WarnKind) => void;
  /** The door's idle limit in minutes, as its answers say. */
  onMinutes: (minutes: number) => void;
  /** The window is over by the door's count, and the door did not send the page to its own page. */
  onZero: (cause: EndCause) => void;
}

export class DoorClock {
  private readonly o: DoorClockOptions;
  private running = false;
  private idleEnd = 0;
  private lifeEnd = 0;
  private lastSent = 0;
  /** When the activity calls of the last minute were sent. */
  private sent: number[] = [];
  private warning = false;
  private reading = false;
  private sending = false;
  private tick: unknown = null;
  private undo: (() => void) | null = null;

  constructor(options: DoorClockOptions) {
    this.o = options;
  }

  /** Starts with the door's first answer (the one that decided the way). */
  start(first: DoorClockAnswer): void {
    if (this.running) return;
    this.running = true;
    // The window's opening counted as use at the door.
    this.lastSent = this.o.timers.now();
    this.observe(first);
    this.undo = listenForPerson(this.o.target, { onEvent: (e: PersonEvent) => this.onEvent(e) });
    this.tick = this.o.timers.setInterval(() => void this.onTick(), CLOCK_TICK_MS);
  }

  stop(): void {
    if (!this.running) return;
    this.running = false;
    this.undo?.();
    this.undo = null;
    if (this.tick !== null) this.o.timers.clearInterval(this.tick);
    this.tick = null;
    this.setWarning(false);
  }

  /** When the window ends by the page's own count (the earlier of the idle and the life end). */
  ends(): number {
    return Math.min(this.idleEnd, this.lifeEnd);
  }

  /** Which end comes next. */
  next(): WarnKind {
    return this.lifeEnd <= this.idleEnd ? 'life' : 'idle';
  }

  private observe(c: DoorClockAnswer): void {
    const now = this.o.timers.now();
    this.idleEnd = now + c.idle_seconds_left * 1000;
    this.lifeEnd = now + c.life_seconds_left * 1000;
    this.o.onMinutes(c.idle_minutes);
    if (this.ends() - now > WARN_MS) this.setWarning(false);
  }

  private setWarning(on: boolean): void {
    if (this.warning === on && !on) return;
    this.warning = on;
    this.o.onWarn(on ? Math.max(0, this.ends() - this.o.timers.now()) : null, this.next());
  }

  /** One event of the person's. Returns true when it caused an activity call. */
  onEvent(event: PersonEvent): boolean {
    if (!this.running || !event.isTrusted || this.sending) return false;
    const now = this.o.timers.now();
    if (!this.warning && now - this.lastSent < ACTIVITY_GAP_MS) return false;
    this.sent = this.sent.filter((at) => now - at < ACTIVITY_WINDOW_MS);
    if (this.sent.length >= ACTIVITY_MAX) return false;
    this.sent.push(now);
    this.lastSent = now;
    void this.activity();
    return true;
  }

  /** One activity call at a time: input while one is under way waits for its answer. */
  private async activity(): Promise<void> {
    let r: ClockRead;
    this.sending = true;
    try {
      r = await this.o.sendActivity();
    } catch {
      return;
    } finally {
      this.sending = false;
    }
    if (!this.running) return;
    if (r.kind === 'clock') this.observe(r.clock);
    else if (r.kind === 'followed') this.stop();
  }

  private async onTick(): Promise<void> {
    if (!this.running) return;
    const now = this.o.timers.now();
    const left = this.ends() - now;
    // Past the grace, nothing under way is waited for any longer: neither a
    // request of the screens nor a read that has not answered (its late
    // answer finds the clock stopped and changes nothing).
    if (left <= -END_GRACE_MS) {
      this.stop();
      this.o.onZero('unknown');
      return;
    }
    if (this.reading) return;
    if (left <= 0) {
      if (this.o.busy()) return;
      this.reading = true;
      const r = await this.read();
      this.reading = false;
      if (!this.running) return;
      if (r.kind === 'followed') {
        this.stop();
        return;
      }
      if (r.kind === 'clock') this.observe(r.clock);
      if (r.kind === 'failed' || this.ends() <= this.o.timers.now()) {
        this.stop();
        this.o.onZero(endCause(r) ?? 'unknown');
      }
      return;
    }
    if (left <= WARN_MS && !this.warning) {
      this.reading = true;
      const r = await this.read();
      this.reading = false;
      if (!this.running) return;
      if (r.kind === 'followed') {
        this.stop();
        return;
      }
      if (r.kind === 'clock') this.observe(r.clock);
      // Failed: the page's own count decides. A state that gives more time
      // than that moves the end, and the read is made again before it.
      if (this.ends() - this.o.timers.now() <= WARN_MS) this.setWarning(true);
      return;
    }
    if (this.warning) this.o.onWarn(Math.max(0, left), this.next());
  }

  private async read(): Promise<ClockRead> {
    try {
      return await this.o.readState();
    } catch {
      return { kind: 'failed' };
    }
  }
}
