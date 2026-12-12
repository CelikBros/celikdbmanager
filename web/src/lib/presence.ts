// The presence report (internal/core/httpapi/routes.go, POST /presence): the
// only request that extends the sign-in. The page sends it when the person
// moves the pointer, types or touches, at most once a minute, and never from a
// timer, a refresh or a poll. A forgotten report signs the person out early; it
// can never keep an unattended window alive.
//
// Only events the browser marks as the person's own (isTrusted) count: an
// event a script dispatches is not the person.

/** The shortest gap between two reports. */
export const PRESENCE_GAP_MS = 60_000;

/** The events that count as the person being at the screen. */
export const PRESENCE_EVENTS = ['pointerdown', 'pointermove', 'keydown', 'touchstart', 'wheel'] as const;

export interface PersonEvent {
  isTrusted: boolean;
}

export class PresenceReporter {
  private readonly send: () => Promise<unknown>;
  private readonly now: () => number;
  private last: number | null = null;
  private inFlight = false;
  private stopped = false;

  /**
   * send makes the request; now is the clock in milliseconds. The sign-in
   * itself starts the idle limit, so the first report may follow it only a
   * minute later: call started() when the sign-in begins.
   */
  constructor(send: () => Promise<unknown>, now: () => number = Date.now) {
    this.send = send;
    this.now = now;
  }

  /** The sign-in began (or was reported) at this moment. */
  started(at: number = this.now()): void {
    this.last = at;
    this.stopped = false;
  }

  /** No more reports: the person signed out or the sign-in ended. */
  stop(): void {
    this.stopped = true;
  }

  /**
   * One event of the person's. Returns true when it caused a report. The
   * report is never repeated or retried by itself: the next event decides.
   */
  onEvent(event: PersonEvent): boolean {
    if (this.stopped || !event.isTrusted || this.inFlight) return false;
    const now = this.now();
    if (this.last !== null && now - this.last < PRESENCE_GAP_MS) return false;
    this.last = now;
    this.inFlight = true;
    void this.send()
      .catch(() => undefined)
      .finally(() => {
        this.inFlight = false;
      });
    return true;
  }
}

/**
 * Listens for the person's events on target; returns the function that stops
 * listening. The hearer is the presence report, or in the panel way the
 * door's clock (doorClock.ts).
 */
export function listenForPerson(target: EventTarget, reporter: { onEvent(event: PersonEvent): unknown }): () => void {
  const handler = (event: Event) => {
    reporter.onEvent(event);
  };
  for (const name of PRESENCE_EVENTS) target.addEventListener(name, handler, { capture: true, passive: true });
  return () => {
    for (const name of PRESENCE_EVENTS) target.removeEventListener(name, handler, { capture: true });
  };
}
