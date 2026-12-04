// What a screen offers comes from what the connected engine's driver says it
// can do (docs/DRIVER-MODEL.md, "Features and answers"): the session's set, as
// POST /connections/{id}/open returns it. A feature the set does not answer for,
// or answers "not supported", is not offered and not shown greyed out.

import type { Feature } from './wire.ts';

/** The shared features the screens of this version read. */
export const FEATURE = {
  treeBrowse: 'tree.browse',
  dataRead: 'data.read',
  countEstimate: 'data.count_estimate',
  sqlRun: 'sql.run',
  sqlCancel: 'sql.cancel',
  activityList: 'activity.list',
} as const;

export function has(features: Feature[], id: string): boolean {
  const answer = features.find((f) => f.id === id);
  return answer !== undefined && (answer.support === 'supported' || answer.support === 'differs');
}
