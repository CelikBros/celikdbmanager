import { useCallback, useEffect, useRef, useState } from 'react';

import { ApiError, connectionPath, consolePath, type Client } from '../lib/api.ts';
import { runScript } from '../lib/run.ts';
import type { ConsoleStatus, RunAnswer, Statement } from '../lib/wire.ts';

// The SQL console of an open connection. It is held by the workspace, so that
// a script keeps running, and an open transaction stays visible, while the
// person looks at another view.
//
// A console lives on the program side until it is closed, its connection is
// closed, or it goes 10 minutes without running anything; closing rolls back a
// transaction left open in it (internal/core/work/work.go, ConsoleIdle).

/** How often the console's state is read while nothing runs; reading extends nothing. */
const STATUS_MS = 20_000;

export type ConsoleNote = 'cancelled' | 'closed_tx' | null;

export interface ConsoleView {
  scope: string[] | null;
  running: boolean;
  startedAt: number | null;
  inTransaction: boolean;
  answer: RunAnswer | null;
  /** The script the shown answer belongs to. */
  answeredScript: string;
  error: unknown;
  confirm: { script: string; statements: Statement[]; token: string } | null;
  confirmBusy: boolean;
  note: ConsoleNote;
  stopping: boolean;
}

const EMPTY: ConsoleView = {
  scope: null,
  running: false,
  startedAt: null,
  inTransaction: false,
  answer: null,
  answeredScript: '',
  error: null,
  confirm: null,
  confirmBusy: false,
  note: null,
  stopping: false,
};

function samePath(a: string[] | null, b: string[]): boolean {
  return a !== null && a.length === b.length && a.every((x, i) => x === b[i]);
}

export function useConsole(client: Client, connId: string, onFinished: (answer: RunAnswer) => void) {
  const [view, setView] = useState<ConsoleView>(EMPTY);
  const idRef = useRef<string | null>(null);
  const viewRef = useRef(view);
  viewRef.current = view;
  const abortRef = useRef<AbortController | null>(null);
  const finishedRef = useRef(onFinished);
  finishedRef.current = onFinished;

  const patch = (p: Partial<ConsoleView>) => setView((v) => ({ ...v, ...p }));

  /** The console was found closed on the program's side. */
  const lost = useCallback(() => {
    const hadTx = viewRef.current.inTransaction;
    idRef.current = null;
    setView((v) => ({ ...v, scope: null, inTransaction: false, note: hadTx ? 'closed_tx' : v.note }));
    return hadTx;
  }, []);

  const ensure = useCallback(
    async (scope: string[]): Promise<string> => {
      const current = idRef.current;
      if (current && samePath(viewRef.current.scope, scope)) return current;
      if (current) {
        idRef.current = null;
        try {
          await client.del(consolePath(connId, current));
        } catch {
          // Already closed.
        }
      }
      const made = await client.post<{ console: string }>(connectionPath(connId, '/consoles'), { path: scope });
      idRef.current = made.console;
      patch({ scope });
      return made.console;
    },
    [client, connId],
  );

  const finish = (answer: RunAnswer, script: string) => {
    setView((v) => ({
      ...v,
      running: false,
      startedAt: null,
      stopping: false,
      answer,
      answeredScript: script,
      inTransaction: answer.in_transaction,
      error: null,
      confirm: null,
      confirmBusy: false,
    }));
    finishedRef.current(answer);
  };

  const fail = (err: unknown) => {
    setView((v) => ({ ...v, running: false, startedAt: null, stopping: false, error: err, confirm: null, confirmBusy: false }));
  };

  const go = useCallback(
    async (script: string, scope: string[], token: string, retried = false): Promise<void> => {
      const controller = new AbortController();
      abortRef.current = controller;
      try {
        const id = await ensure(scope);
        const out = await runScript(client, connId, id, script, token, controller.signal);
        if (out.kind === 'confirm') {
          setView((v) => ({ ...v, running: false, startedAt: null, confirm: { script: out.script, statements: out.statements, token: out.token }, confirmBusy: false }));
          return;
        }
        finish(out.answer, script);
      } catch (err) {
        if (err instanceof DOMException && err.name === 'AbortError') return;
        if (err instanceof ApiError && err.status === 404 && err.code === 'not_found' && idRef.current !== null) {
          // The console was closed on the program's side before this run
          // began, so nothing of the script ran. Run it again in a new
          // console only if no transaction was lost with the old one:
          // otherwise its statements would run outside the transaction the
          // person meant them for.
          // A confirmation token belongs to the old console; the new one
          // asks again.
          const hadTx = lost();
          if (!hadTx && !retried) return go(script, scope, '', true);
          fail(null);
          return;
        }
        fail(err);
      }
    },
    [client, connId, ensure, lost],
  );

  const run = useCallback(
    (script: string, scope: string[]) => {
      if (viewRef.current.running) return;
      patch({ running: true, startedAt: Date.now(), error: null, note: null, confirm: null, answer: null, stopping: false });
      void go(script, scope, '');
    },
    [go],
  );

  const confirmRun = useCallback(() => {
    const c = viewRef.current.confirm;
    const scope = viewRef.current.scope;
    if (!c || scope === null) return;
    // The same script, with the token: the program runs it only if it is
    // exactly the script the token was given for.
    setView((v) => ({ ...v, confirm: null, running: true, startedAt: Date.now(), error: null }));
    void go(c.script, scope, c.token);
  }, [go]);

  const cancelConfirm = useCallback(() => {
    setView((v) => ({ ...v, confirm: null, note: 'cancelled' }));
  }, []);

  const stop = useCallback(async () => {
    const id = idRef.current;
    if (!id || !viewRef.current.running) return;
    patch({ stopping: true });
    try {
      await client.post(consolePath(connId, id, '/stop'));
    } catch (err) {
      patch({ stopping: false, error: err });
    }
  }, [client, connId]);

  // The console's state, read now and then while nothing runs.
  useEffect(() => {
    const timer = setInterval(async () => {
      const id = idRef.current;
      if (!id || viewRef.current.running) return;
      try {
        const s = await client.get<ConsoleStatus>(consolePath(connId, id));
        if (idRef.current === id) patch({ inTransaction: s.in_transaction });
      } catch (err) {
        if (err instanceof ApiError && err.status === 404 && idRef.current === id) lost();
      }
    }, STATUS_MS);
    return () => clearInterval(timer);
  }, [client, connId, lost]);

  // Leaving the workspace ends a run that is still waiting and closes the
  // console, so that none is left open behind a closed view (the program
  // allows only a few per connection and per sign-in).
  useEffect(
    () => () => {
      abortRef.current?.abort();
      const id = idRef.current;
      idRef.current = null;
      if (id) void client.del(consolePath(connId, id)).catch(() => undefined);
    },
    [client, connId],
  );

  return { view, run, confirmRun, cancelConfirm, stop };
}
