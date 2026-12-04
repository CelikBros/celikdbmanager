// Stopping a running statement from the list of what runs on the server
// (screens/Activity.tsx). An entry's id names one run of one statement: the
// program gives it a new id when the connection runs its next statement, and
// its start time stays the same from one reading to the next
// (internal/core/httpapi, activity). So the Stop window follows the list by
// id alone: it stays open only while each refresh still shows that id, and
// the stop request is sent only for an id seen in a refresh made when the
// person confirmed. A statement that ended in between is answered with
// not_found by the program, which means the same: nothing was stopped.

import { ApiError } from './api.ts';
import type { ActivityEntry } from './wire.ts';

/** Whether the list still shows the statement. */
export function stillRuns(list: ActivityEntry[], entry: Pick<ActivityEntry, 'id'>): boolean {
  return list.some((a) => a.id === entry.id);
}

export function stopBody(entry: Pick<ActivityEntry, 'id'>): { id: string } {
  return { id: entry.id };
}

export type StopOutcome = { kind: 'stopped' } | { kind: 'ended' } | { kind: 'failed'; error: unknown };

/**
 * Confirm in the Stop window: the list is read once more, and the request is
 * sent only if the statement is still in it. An answer that the statement is
 * not found means it ended meanwhile.
 */
export async function stopStatement(
  target: Pick<ActivityEntry, 'id'>,
  io: { read: () => Promise<{ list: ActivityEntry[] } | { error: unknown }>; send: (body: { id: string }) => Promise<unknown> },
): Promise<StopOutcome> {
  const fresh = await io.read();
  if ('error' in fresh) return { kind: 'failed', error: fresh.error };
  if (!stillRuns(fresh.list, target)) return { kind: 'ended' };
  try {
    await io.send(stopBody(target));
    return { kind: 'stopped' };
  } catch (err) {
    if (err instanceof ApiError && err.code === 'not_found') return { kind: 'ended' };
    return { kind: 'failed', error: err };
  }
}
