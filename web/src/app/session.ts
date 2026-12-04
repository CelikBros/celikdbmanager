import { useCallback, useEffect, useRef, useState } from 'react';

import type { Client } from '../lib/api.ts';
import { IdleClock, type EndReason } from '../lib/idle.ts';
import { listenForPerson, PresenceReporter } from '../lib/presence.ts';
import type { State } from '../lib/wire.ts';

// The signed-in page's watch over its own sign-in:
//
//   - the person's own pointer, key and touch events are reported through
//     POST /presence, at most once a minute (presence.ts);
//   - GET /state is read now and then to learn how long the sign-in has left;
//     reading it extends nothing (routes.go, state);
//   - when the sign-in is found ended (by the state, or by any request that
//     answers sign_in_required), the page goes back to the sign-in screen and
//     says why.

export interface SessionWatch {
  /** Milliseconds left before the idle limit, when the page should warn; else null. */
  warnLeft: number | null;
}

export function useSessionWatch(client: Client, active: boolean, onEnded: (reason: EndReason, limitMinutes: number | null) => void): SessionWatch {
  const clock = useRef(new IdleClock());
  const [warnLeft, setWarnLeft] = useState<number | null>(null);
  const endedRef = useRef(onEnded);
  endedRef.current = onEnded;

  const end = useCallback(() => {
    const reason = clock.current.reason(Date.now());
    const minutes = clock.current.limitMinutes();
    clock.current.reset();
    setWarnLeft(null);
    endedRef.current(reason, minutes);
  }, []);

  useEffect(() => {
    if (!active) return;
    let stopped = false;
    let timer: ReturnType<typeof setTimeout> | undefined;

    const readState = async () => {
      if (stopped) return;
      try {
        const state = await client.get<State>('/api/v1/state');
        if (stopped) return;
        if (!state.signed_in) {
          stopped = true;
          client.forgetKey();
          end();
          return;
        }
        clock.current.observe(state.idle_remaining_seconds, Date.now());
      } catch {
        // The program did not answer: the next reading decides.
      }
      schedule();
    };
    const schedule = () => {
      if (stopped) return;
      if (timer !== undefined) clearTimeout(timer);
      timer = setTimeout(() => void readState(), clock.current.nextPoll(Date.now()));
    };

    const reporter = new PresenceReporter(async () => {
      await client.post('/api/v1/presence');
      // The report restarted the limit: read the new remaining time.
      if (timer !== undefined) clearTimeout(timer);
      void readState();
    });
    reporter.started();
    const unlisten = listenForPerson(window, reporter);
    const unended = client.onSignInEnded(() => {
      if (stopped) return;
      stopped = true;
      end();
    });
    void readState();

    // The warning's countdown is a display only: it sends nothing.
    const tick = setInterval(() => {
      const now = Date.now();
      setWarnLeft(clock.current.shouldWarn(now) ? clock.current.remaining(now) : null);
    }, 1000);

    return () => {
      stopped = true;
      reporter.stop();
      unlisten();
      unended();
      if (timer !== undefined) clearTimeout(timer);
      clearInterval(tick);
      clock.current.reset();
      setWarnLeft(null);
    };
  }, [active, client, end]);

  return { warnLeft };
}
