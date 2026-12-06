// The caution of a table or view (POST .../describe's "caution"): reading its
// rows may run, with the reader's rights, code that other accounts wrote. The
// rows are then read, and counted exactly, only once the person has accepted
// the caution, each request carrying its token as "acknowledged"; the
// program keeps no acknowledgement and refuses a request without the present
// token (409 caution, carrying the caution as it stands now). The engine's
// estimate of the rows reads none of them and needs no acknowledgement.
//
// An accepted token lives in the memory of one open document only: never in
// storage or an address, gone when the document is closed, never carried to
// another document of the same relation. This module is the pure part: what
// the document holds, and how a description, a refusal or the person's
// choice changes it.

import { ApiError, cautionOf } from './api.ts';
import type { Caution } from './wire.ts';

export type CautionState =
  /** Not described yet: the rows wait. */
  | { kind: 'unknown' }
  /** Nothing is asked: the rows are read without a token. */
  | { kind: 'none' }
  /** The person is asked. changed: they had accepted a caution that no longer holds. */
  | { kind: 'asked'; caution: Caution; changed: boolean }
  /** Accepted: every read and exact count carries caution.token. */
  | { kind: 'accepted'; caution: Caution };

export const UNKNOWN: CautionState = { kind: 'unknown' };

/**
 * After a description: its caution (null or absent: none). A caution whose
 * token is the one accepted stays accepted; another one is asked, and said
 * changed when one had been accepted.
 */
export function fromDescribe(prev: CautionState, wire: unknown): CautionState {
  const c = cautionOf(wire);
  if (c === null) return { kind: 'none' };
  if (prev.kind === 'accepted' && prev.caution.token === c.token) return { kind: 'accepted', caution: c };
  if (prev.kind === 'asked' && prev.caution.token === c.token) return { kind: 'asked', caution: c, changed: prev.changed };
  return { kind: 'asked', caution: c, changed: prev.kind === 'accepted' || (prev.kind === 'asked' && prev.changed) };
}

/**
 * After a description failed: rows not yet allowed are read without a token
 * (the program still refuses a read the caution holds, and that refusal
 * asks); what was known stays.
 */
export function fromDescribeFailure(prev: CautionState): CautionState {
  return prev.kind === 'unknown' ? { kind: 'none' } : prev;
}

/**
 * After a read or a count was refused with caution. sent is the token the
 * request carried ('' for none): a refusal of a sent token says the caution
 * changed since it was accepted. A refusal of a token no longer held (an
 * answer to an earlier request) changes nothing.
 */
export function fromRefusal(prev: CautionState, caution: Caution, sent: string): CautionState {
  const held = prev.kind === 'accepted' ? prev.caution.token : '';
  if (sent !== held) return prev;
  if (prev.kind === 'asked' && prev.caution.token === caution.token) return prev;
  return { kind: 'asked', caution, changed: sent !== '' || (prev.kind === 'asked' && prev.changed) };
}

/** The person accepted the caution shown. */
export function accept(prev: CautionState): CautionState {
  return prev.kind === 'asked' ? { kind: 'accepted', caution: prev.caution } : prev;
}

/** Whether rows may be read now, and the token each read and exact count carries ('' for none). */
export interface Gate {
  allowed: boolean;
  acknowledged: string;
}

export function gateOf(state: CautionState): Gate {
  switch (state.kind) {
    case 'none':
      return { allowed: true, acknowledged: '' };
    case 'accepted':
      return { allowed: true, acknowledged: state.caution.token };
    default:
      return { allowed: false, acknowledged: '' };
  }
}

/** A read's or an exact count's body with the gate's token, when there is one. */
export function withToken<T extends object>(body: T, gate: Gate): T & { acknowledged?: string } {
  return gate.acknowledged === '' ? body : { ...body, acknowledged: gate.acknowledged };
}

/** The caution a refused read or count carries; null for any other answer. */
export function refusedBy(err: unknown): Caution | null {
  return err instanceof ApiError && err.code === 'caution' ? err.caution : null;
}
