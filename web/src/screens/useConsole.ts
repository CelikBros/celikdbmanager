import { useEffect, useRef, useState, useSyncExternalStore } from 'react';

import type { Client } from '../lib/api.ts';
import { ConsoleSession, type ConsoleView } from '../lib/consoleSession.ts';
import type { RunAnswer } from '../lib/wire.ts';

// The SQL console of an open connection, for the workspace: the session
// itself is lib/consoleSession.ts.

export type { ConsoleView } from '../lib/consoleSession.ts';

/** How often the console's state is read while nothing runs; reading extends nothing. */
const STATUS_MS = 20_000;

export function useConsole(client: Client, connId: string, onFinished: (answer: RunAnswer) => void): { session: ConsoleSession; view: ConsoleView } {
  const finishedRef = useRef(onFinished);
  finishedRef.current = onFinished;
  const [session] = useState(() => new ConsoleSession(client, connId, { onFinished: (a) => finishedRef.current(a) }));
  const view = useSyncExternalStore(session.subscribe, () => session.state);

  useEffect(() => {
    const timer = setInterval(() => void session.poll(), STATUS_MS);
    return () => clearInterval(timer);
  }, [session]);

  useEffect(() => () => session.close(), [session]);

  return { session, view };
}
