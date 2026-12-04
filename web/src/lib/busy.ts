// The program makes at most eight answers that may be large at once, for the
// whole program (internal/core/httpapi/server.go, maxAnswers and handleLarge:
// the saved connections, a list, a description, a page of rows, the activity
// list, a console's run). One more is refused at once with 429
// too_many_answers; stopping, a console's status, counting, opening and
// closing are never refused.
//
// What the page asked for by itself (a list's own refresh) keeps what it shows
// when refused, and asks again at its next refresh. Only when the refusals go
// on (BUSY_AFTER in a row for the same list) does the list say that the
// program is busy with large answers. What the person asked for is answered
// with the refusal's own sentence at that place (lib/explain.ts).

import { ApiError } from './api.ts';

export const TOO_MANY_ANSWERS = 'too_many_answers';

/** Refusals in a row after which a list says that the program is busy with large answers. */
export const BUSY_AFTER = 3;

/** Whether an error is the program's refusal to make one more large answer now. */
export function tooManyAnswers(err: unknown): boolean {
  return err instanceof ApiError && err.status === 429 && err.code === TOO_MANY_ANSWERS;
}

/**
 * The refusals in a row of a list's own refreshes, after one more refresh:
 * one more for a refusal, none after an answer or any other error.
 */
export function nextRefusals(count: number, err: unknown): number {
  return tooManyAnswers(err) ? count + 1 : 0;
}

/** Whether a list says that the program is busy with large answers. */
export function saysBusy(refusals: number): boolean {
  return refusals >= BUSY_AFTER;
}
