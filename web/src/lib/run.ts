// Running the person's SQL (POST .../consoles/{cid}/run). A script that holds a
// destructive statement, or one the driver could not class, is not run: the
// program answers 409 confirmation_required with those statements (and the
// session statements before them, confirmGroups) and a token that confirms
// exactly this script on this console for the next run it takes with a
// confirmation; that run spends it, whatever becomes of the run. The page
// shows its own confirmation window and repeats the request, with the same
// script and the token, only when the person confirms, and never sends a
// token twice.

import { ApiError, consolePath, type Client } from './api.ts';
import type { ConfirmTarget, RunAnswer, Statement } from './wire.ts';

export type RunOutcome =
  | { kind: 'done'; answer: RunAnswer }
  | { kind: 'confirm'; script: string; statements: Statement[]; token: string; total: number | null; target: ConfirmTarget | null };

export async function runScript(
  client: Pick<Client, 'post'>,
  connId: string,
  consoleId: string,
  script: string,
  confirmation = '',
  signal?: AbortSignal,
): Promise<RunOutcome> {
  const body: { script: string; confirmation?: string } = { script };
  if (confirmation !== '') body.confirmation = confirmation;
  try {
    const answer = await client.post<RunAnswer>(consolePath(connId, consoleId, '/run'), body, signal);
    return { kind: 'done', answer };
  } catch (err) {
    if (err instanceof ApiError && err.status === 409 && err.code === 'confirmation_required') {
      return { kind: 'confirm', script, statements: err.statements, token: err.confirmation, total: err.statementsTotal, target: err.target };
    }
    throw err;
  }
}

/** Effects of the statements that change the session rather than data. */
const MOVES_SESSION = new Set<Statement['effect']>(['session', 'transaction']);

/**
 * The confirmation's statements in two groups, each in script order. The
 * program lists, besides the statements that ask (destructive, or not
 * recognised), every session or transaction statement that stands before the
 * last of them: those may change where, or as whom, the asking statements run
 * (a USE, a SET search_path, a SET ROLE). The window shows them first, apart,
 * never labelled as removing data, and never leaves one out.
 */
export function confirmGroups(statements: Statement[]): { before: Statement[]; asked: Statement[] } {
  return {
    before: statements.filter((s) => MOVES_SESSION.has(s.effect)),
    asked: statements.filter((s) => !MOVES_SESSION.has(s.effect)),
  };
}

/** Whether a finished run may have changed what the tree lists. */
export function changesStructure(answer: RunAnswer): boolean {
  return answer.results.some((r) => r.statement.effect === 'structure' || r.statement.effect === 'destructive' || r.statement.effect === 'unknown');
}
