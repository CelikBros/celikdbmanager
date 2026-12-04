// Stopping a running statement from the list of what runs on the server
// (screens/Activity.tsx). An entry's id names the server process that runs
// it; the same process runs the next statement as soon as this one ends. So
// the Stop window follows the list: it stays open only while each refresh
// still shows the same statement, and the stop request is sent only for a
// statement seen in a refresh made when the person confirmed.
//
// "The same statement" is the same id, the same statement text and the same
// start time. A driver that works out the start time from the time a
// statement has run so far (MariaDB's and MySQL's process list give only
// that) gives a start time that moves by a few milliseconds from one reading
// to the next, and by up to a second where the elapsed time is in whole
// seconds; so start times within SAME_START_MS count as the same.
//
// Known limit of the page alone: two statements of the same text, run one
// after the other by the same process within SAME_START_MS of each other,
// look the same. Only the program can close that, by stopping a statement
// only if it started when the page says (see stopBody).

import type { ActivityEntry } from './wire.ts';

/** Start times this close count as the same statement's. */
export const SAME_START_MS = 1_500;

export function sameStatement(a: ActivityEntry, b: ActivityEntry): boolean {
  if (a.id !== b.id || a.statement !== b.statement) return false;
  const x = Date.parse(a.since);
  const y = Date.parse(b.since);
  if (Number.isNaN(x) || Number.isNaN(y)) return a.since === b.since;
  return Math.abs(x - y) <= SAME_START_MS;
}

/** Whether the list still shows the statement. */
export function stillRuns(list: ActivityEntry[], entry: ActivityEntry): boolean {
  return list.some((a) => sameStatement(a, entry));
}

/**
 * Whether POST .../activity/stop takes the statement's start time. Today it
 * takes only the id (internal/core/httpapi/routes.go, stopBody) and refuses
 * any other field, so the page sends the id alone; when the program takes
 * "since" and stops a statement only if it started then, set this to true and
 * the page sends it (lib/activity.test.ts says what is sent either way).
 */
export const STOP_SENDS_START = false;

export function stopBody(entry: ActivityEntry, sendsStart = STOP_SENDS_START): { id: string; since?: string } {
  return sendsStart ? { id: entry.id, since: entry.since } : { id: entry.id };
}
