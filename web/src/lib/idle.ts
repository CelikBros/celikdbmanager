// What the page knows of the idle limit. The program says, in GET /state, how
// many seconds the sign-in lasts without a presence report; reading the state
// extends nothing. From those answers the page keeps a deadline, so that it can
// warn before the limit and, when the sign-in is found ended, say why.

/** Warn this long before the deadline. */
export const WARN_BEFORE_MS = 2 * 60_000;
/** How often the state is read while signed in; more often near the deadline. */
export const POLL_MS = 30_000;
export const POLL_NEAR_MS = 5_000;
/** The deadline is a reading from another clock: this much either way counts as reached. */
const MARGIN_MS = 5_000;

export type EndReason = 'idle' | 'ended';

export class IdleClock {
  private deadline: number | null = null;
  private longest = 0;

  /** A state answer: seconds remaining, read at this moment. */
  observe(remainingSeconds: number, at: number): void {
    this.deadline = at + remainingSeconds * 1000;
    this.longest = Math.max(this.longest, remainingSeconds);
  }

  reset(): void {
    this.deadline = null;
    this.longest = 0;
  }

  /** Milliseconds until the deadline, or null when unknown. */
  remaining(now: number): number | null {
    return this.deadline === null ? null : Math.max(0, this.deadline - now);
  }

  /** The idle limit in whole minutes, as the longest remaining time seen. */
  limitMinutes(): number | null {
    return this.longest > 0 ? Math.round(this.longest / 60) : null;
  }

  shouldWarn(now: number): boolean {
    const left = this.remaining(now);
    return left !== null && left <= WARN_BEFORE_MS;
  }

  /** How long until the state should be read again. */
  nextPoll(now: number): number {
    const left = this.remaining(now);
    if (left === null) return POLL_MS;
    if (left <= WARN_BEFORE_MS + POLL_MS) return Math.max(1_000, Math.min(POLL_NEAR_MS, left + 1_000));
    return POLL_MS;
  }

  /** Why a sign-in found ended has ended: the idle limit passed, or something else ended it. */
  reason(now: number): EndReason {
    return this.deadline !== null && now >= this.deadline - MARGIN_MS ? 'idle' : 'ended';
  }
}
