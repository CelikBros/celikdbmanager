import { useEffect, useRef, useState } from 'react';

import type { Client } from '../lib/api.ts';
import type { EndReason } from '../lib/idle.ts';
import { browserTimers, sessionStore, SessionWatcher } from '../lib/watch.ts';

// The signed-in page's watch over its own sign-in, for React. Everything it
// does is lib/watch.ts, which the unit tests drive with a fake clock: this
// hook holds no timer and sends nothing itself (src/safety.test.ts checks).

export interface SessionWatch {
  /** Milliseconds left before the idle limit, when the page should warn; else null. */
  warnLeft: number | null;
  /** The idle limit in minutes as the program's answers show it; null before the first. */
  limit: number | null;
}

export function useSessionWatch(
  client: Client,
  active: boolean,
  /** Whether the sign-in began just now; read when the watch starts. */
  fresh: () => boolean,
  onEnded: (reason: EndReason, limitMinutes: number | null) => void,
  /** true while the program has not answered two state readings in a row. */
  onUnreachable: (unreachable: boolean) => void = () => undefined,
): SessionWatch {
  const [warnLeft, setWarnLeft] = useState<number | null>(null);
  const [limit, setLimit] = useState<number | null>(null);
  const endedRef = useRef(onEnded);
  endedRef.current = onEnded;
  const freshRef = useRef(fresh);
  freshRef.current = fresh;
  const unreachableRef = useRef(onUnreachable);
  unreachableRef.current = onUnreachable;

  useEffect(() => {
    if (!active) return;
    const watcher = new SessionWatcher({
      client,
      timers: browserTimers(),
      target: window,
      storage: sessionStore(),
      onEnded: (reason, minutes) => endedRef.current(reason, minutes),
      onWarn: setWarnLeft,
      onUnreachable: (u) => unreachableRef.current(u),
      onLimit: setLimit,
    });
    watcher.start(freshRef.current());
    return () => watcher.stop();
  }, [active, client]);

  return { warnLeft, limit };
}
