// One change of a table's structure between its request and its result
// (lib/design.ts makes the request): planned, shown, run once, or refused with
// what to do about it. The screens hold one per open designer, and one for a
// rename, an emptying or a drop asked from the tree.
//
//   plan(body)  asks the program for the plan (POST .../tables/plan) with the
//               caution token accepted here, if any, and shows it;
//   run()       runs the plan shown by its identifier (POST .../tables/run),
//               unless the page takes it for expired: then it is planned again
//               and shown, never sent. The page never sends SQL;
//   again()     plans the same change again (a lock, an expired or spent plan);
//   accept()    keeps the token of the caution that refused the change, for
//               this flow only, and plans again with it;
//   close()     forgets the change; an answer still on its way is dropped,
//               except a run that succeeded: that is still said (onDone), and
//               a run whose outcome is not known (onUnanswered).
//
// A plan or a run the page gave up before sending it (AbortError: its
// connection went, or the page left; lib/openConn.ts, closeSettled) is no
// failure: nothing is said of it, and the flow holds nothing any more.
//
// The token lives in memory only, never in storage or an address.

import { ApiError, DOOR_HOLD, unknownOutcome } from './api.ts';
import { planDeadline, planExpired, UNANSWERED, UNANSWERED_HELD } from './change.ts';
import { TABLE_PLAN_PATH, TABLE_RUN_PATH, type TablePlan, type TablePlanBody, type TableResult } from './tableWire.ts';
import type { Caution } from './wire.ts';

/**
 * What the screen does about a refusal:
 *   reread       the table is no longer what was read (structure_changed): read it again;
 *                the staged edits are listed, never applied to the table read now;
 *   replan       another session holds the table (locked), the plan expired or ran: plan again;
 *   acknowledge  a caution holds the change: show it, plan again with its token once accepted;
 *   stopped      the run passed its time limit: what is left is what the plan said;
 *   unanswered   the run was sent and no answer came, or the panel's door held it after
 *                passing it on or perhaps: it may or may not have run; the window
 *                closes, and the plan is never offered again;
 *   correct      the program or the engine refused what was asked: its words, at the edit
 *                they are about where the program says which (op), the edits kept;
 *   general      anything else, explained as any failure is.
 */
export type TableFix = 'reread' | 'replan' | 'acknowledge' | 'stopped' | 'unanswered' | 'correct' | 'general';

export interface TableProblem {
  code: string;
  fix: TableFix;
  /** The program's or the engine's own words, without the place of the operation. */
  words: string;
  caution: Caution | null;
  /** The operation of the request the refusal is about, from 0; null when not said. */
  op: number | null;
  error: unknown;
}

/** The engine's refusals of a change it was asked for, each with its words (422). */
const ENGINE_REFUSALS: ReadonlySet<string> = new Set(['warning', 'statement_rejected', 'constraint_violated', 'engine_error', 'not_supported', 'denied', 'not_found', 'syntax_error']);

/**
 * The operation an invalid_request is about: the answer's index where the
 * program gives one, else the place its message starts with
 * ("ops[2]: ...", internal/engine/change.go, InputError.Error).
 */
export function refusedOp(error: ApiError): { op: number | null; words: string } {
  const m = /^ops\[(\d+)\]: ([\s\S]*)$/.exec(error.detail);
  const op = error.index ?? (m ? Number(m[1]) : null);
  return { op, words: m ? m[2]! : error.detail };
}

/**
 * A window of the tree's actions ending (closed, given up, or its run done)
 * takes away only itself, by the count it was opened with (n), never a newer
 * window opened since: an answer that comes late to an older window must not
 * take the window shown now, nor what that one may still have to say.
 */
export function withoutWindow<T extends { n: number }>(n: number): (shown: T | null) => T | null {
  return (shown) => (shown !== null && shown.n === n ? null : shown);
}

/** A request the page gave up before sending it (head of this file). */
function givenUp(error: unknown): boolean {
  return error instanceof DOMException && error.name === 'AbortError';
}

export function tableProblem(error: unknown, phase: 'plan' | 'run'): TableProblem {
  if (!(error instanceof ApiError)) return { code: 'unknown', fix: 'general', words: '', caution: null, op: null, error };
  const base = { code: error.code, words: error.detail, caution: null, op: null, error };
  if (error.status === 409 && error.code === 'structure_changed') return { ...base, fix: 'reread' };
  // Sent and no answer came, or held by the panel's door after it was (or
  // may have been) passed on: it may or may not have run.
  if (phase === 'run' && unknownOutcome(error) === 'run') return { ...base, code: error.code === DOOR_HOLD ? UNANSWERED_HELD : UNANSWERED, fix: 'unanswered' };
  if (error.status === 409 && error.code === 'locked') return { ...base, fix: 'replan' };
  if (error.status === 409 && error.code === 'caution' && error.caution) return { ...base, fix: 'acknowledge', caution: error.caution };
  if (error.status === 404 && error.code === 'not_found' && phase === 'run') return { ...base, code: 'plan_gone', fix: 'replan' };
  if (error.code === 'time_limit') return { ...base, fix: phase === 'run' ? 'stopped' : 'replan' };
  if (error.status === 400 && error.code === 'invalid_request') {
    const at = refusedOp(error);
    return { ...base, fix: 'correct', words: at.words, op: at.op };
  }
  if (error.status === 422 && ENGINE_REFUSALS.has(error.code)) return { ...base, fix: 'correct' };
  return { ...base, fix: 'general' };
}

/** The refusals the plan's window explains in words of its own (design.problem.<code>); any other is explained as every failure is. */
export const TABLE_PROBLEM_CODES = [UNANSWERED, UNANSWERED_HELD, 'structure_changed', 'locked', 'plan_gone', 'caution', 'time_limit', 'invalid_request', 'engine_error'] as const;

export interface TableFlowState {
  body: TablePlanBody;
  phase: 'planning' | 'shown' | 'running' | 'failed';
  plan: TablePlan | null;
  /** When the page takes the plan for expired (ms, by now()). */
  deadline: number;
  problem: TableProblem | null;
}

export interface TableFlowDeps {
  /** Posts to a path under the connection; the answer, or an ApiError. */
  post: <T>(path: string, body: unknown) => Promise<T>;
  now: () => number;
}

export class TableFlow {
  private state: TableFlowState | null = null;
  private seq = 0;
  private token = '';
  private readonly listeners = new Set<() => void>();
  private readonly deps: TableFlowDeps;
  /** Called once a run succeeded, with its answer and the change's body. */
  onDone: (result: TableResult, body: TablePlanBody) => void = () => undefined;
  /** Called once a run's outcome is not known (fix unanswered), with the change's body; also after the window closed. */
  onUnanswered: (body: TablePlanBody) => void = () => undefined;

  constructor(deps: TableFlowDeps) {
    this.deps = deps;
  }

  get(): TableFlowState | null {
    return this.state;
  }

  /** The caution token every plan carries now ('' for none). */
  acknowledged(): string {
    return this.token;
  }

  subscribe(listener: () => void): () => void {
    this.listeners.add(listener);
    return () => this.listeners.delete(listener);
  }

  private set(state: TableFlowState | null): void {
    this.state = state;
    for (const l of this.listeners) l();
  }

  async plan(body: TablePlanBody): Promise<void> {
    const n = ++this.seq;
    const sent = { ...body, acknowledged: this.token };
    this.set({ body: sent, phase: 'planning', plan: null, deadline: 0, problem: null });
    try {
      const plan = await this.deps.post<TablePlan>(TABLE_PLAN_PATH, sent);
      if (this.seq !== n) return;
      this.set({ body: sent, phase: 'shown', plan, deadline: planDeadline(this.deps.now(), plan.expires_in_seconds), problem: null });
    } catch (error) {
      if (this.seq !== n) return;
      if (givenUp(error)) return this.set(null);
      this.set({ body: sent, phase: 'failed', plan: null, deadline: 0, problem: tableProblem(error, 'plan') });
    }
  }

  async run(): Promise<void> {
    const f = this.state;
    if (!f || f.phase !== 'shown' || !f.plan) return;
    // A plan about to die is planned again and shown, never sent.
    if (planExpired(this.deps.now(), f.deadline)) return this.plan(f.body);
    const n = ++this.seq;
    const shown = f.plan;
    this.set({ ...f, phase: 'running' });
    try {
      const result = await this.deps.post<TableResult>(TABLE_RUN_PATH, { plan: shown.plan });
      // A change that ran is said even when the window was closed meanwhile:
      // the screens must read the table again.
      if (this.seq === n) this.set(null);
      this.onDone(result, f.body);
    } catch (error) {
      const problem = tableProblem(error, 'run');
      // It may have run: said even when the window was closed meanwhile.
      if (problem.fix === 'unanswered') this.onUnanswered(f.body);
      if (this.seq !== n) return;
      if (givenUp(error)) return this.set(null);
      // The plan stays beside the refusal: what a stopped run leaves is what it said.
      this.set({ ...f, phase: 'failed', problem });
    }
  }

  async again(): Promise<void> {
    if (this.state) return this.plan(this.state.body);
  }

  async accept(): Promise<void> {
    const f = this.state;
    if (!f?.problem?.caution) return;
    this.token = f.problem.caution.token;
    return this.plan(f.body);
  }

  close(): void {
    this.seq++;
    this.set(null);
  }
}
