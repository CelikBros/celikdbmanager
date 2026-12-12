import { useEffect, useRef, useState } from 'react';

import type { Client, RawAnswer } from '../lib/api.ts';
import { readDoor } from '../lib/door.ts';
import { DoorClock, readClock, warnMinutes, type ClockRead, type DoorClockAnswer, type EndCause, type WarnKind } from '../lib/doorClock.ts';
import { browserTimers } from '../lib/watch.ts';

// The panel way's clock, for React. Everything it does is lib/doorClock.ts,
// which the unit tests drive with a fake clock: this hook holds no timer and
// sends nothing itself. The two door requests go through the client's raw
// requests, so that only their caller reads them: a marked refusal is
// followed here (leave), anything else that is not the door's clock counts
// as a failed read.

export interface DoorWatch {
  /** Milliseconds left while the warning shows; null otherwise. */
  warnLeft: number | null;
  /** Which end the warning is about. */
  warnKind: WarnKind;
  /** The whole minutes the warning's sentence says, fixed while it shows and its end stays the same. */
  warnMinutes: number;
  /** The door's idle limit in minutes; null before its first answer. */
  minutes: number | null;
}

/** A door clock request's answer, as the clock reads it; a marked refusal is followed. */
export function clockRead(a: RawAnswer, leave: (to: string) => void): ClockRead {
  const r = readDoor(a.status, a.marked, a.retryAfter, a.data);
  if (r.kind === 'leave') {
    leave(r.to);
    return { kind: 'followed' };
  }
  const clock = r.kind === 'door' ? readClock(a.data) : null;
  return clock ? { kind: 'clock', clock } : { kind: 'failed' };
}

export function useDoorClock(
  client: Client,
  /** The door's first answer while the panel way's workspace shows; null otherwise. */
  first: DoorClockAnswer | null,
  leave: (to: string) => void,
  /** The page's own count reached zero and the door did not send the page to its own page. */
  onZero: (cause: EndCause, minutes: number | null) => void,
): DoorWatch {
  const [warnLeft, setWarnLeft] = useState<number | null>(null);
  const [warn, setWarn] = useState<{ kind: WarnKind; minutes: number }>({ kind: 'idle', minutes: 2 });
  const [minutes, setMinutes] = useState<number | null>(first?.idle_minutes ?? null);
  const leaveRef = useRef(leave);
  leaveRef.current = leave;
  const zeroRef = useRef(onZero);
  zeroRef.current = onZero;
  const minutesRef = useRef<number | null>(null);

  useEffect(() => {
    if (first === null) return;
    let shown: WarnKind | null = null;
    const clock = new DoorClock({
      timers: browserTimers(),
      target: window,
      readState: async () => clockRead(await client.raw('GET', '/.celikpanel/state'), (to) => leaveRef.current(to)),
      sendActivity: async () => clockRead(await client.raw('POST', '/.celikpanel/activity'), (to) => leaveRef.current(to)),
      busy: () => client.busy(),
      onWarn: (left, kind) => {
        // The sentence's minutes are taken when the warning starts, or when
        // the end it is about changes, and stay still while it shows.
        if (left !== null && shown !== kind) setWarn({ kind, minutes: warnMinutes(left) });
        shown = left === null ? null : kind;
        setWarnLeft(left);
      },
      onMinutes: (m) => {
        minutesRef.current = m;
        setMinutes(m);
      },
      onZero: (cause) => zeroRef.current(cause, minutesRef.current),
    });
    clock.start(first);
    return () => {
      clock.stop();
      setWarnLeft(null);
    };
  }, [client, first]);

  return { warnLeft, warnKind: warn.kind, warnMinutes: warn.minutes, minutes };
}
