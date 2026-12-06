// One change between its request and its result (lib/change.ts): planned,
// shown, run once, or refused with what to do about it. The screens hold one
// per open table document (screens/RowEdit.tsx, useChangeFlow).
//
//   plan(body)  asks the program for the plan (POST .../changes/plan) with the
//               caution token accepted in this document, if any, and shows it;
//   run()       runs the plan shown by its identifier (POST .../changes/run),
//               unless the page takes it for expired: then it is planned again
//               and shown, never sent;
//   again()     plans the same change again (a lock, an expired or spent plan);
//   accept()    keeps the token of the caution that refused the change, for
//               this document only, and plans again with it;
//   close()     forgets the change; an answer still on its way is dropped.
//
// The token lives in memory only, never in storage or an address, and goes
// with every later plan of the document until a plan is refused with another.

import { changeProblem, planDeadline, planExpired, withAcknowledged, type ChangeProblem } from './change.ts';
import type { ChangeAnswer, ChangeBody, Plan } from './wire.ts';

export interface FlowState {
  body: ChangeBody;
  phase: 'planning' | 'shown' | 'running' | 'failed';
  plan: Plan | null;
  /** When the page takes the plan for expired (ms, by now()). */
  deadline: number;
  problem: ChangeProblem | null;
}

export interface FlowDeps {
  /** Posts to a path under the connection; the answer, or an ApiError. */
  post: <T>(path: string, body: unknown) => Promise<T>;
  now: () => number;
}

export const PLAN_PATH = '/changes/plan';
export const RUN_PATH = '/changes/run';

export class ChangeFlow {
  private state: FlowState | null = null;
  private seq = 0;
  private token = '';
  private readonly listeners = new Set<() => void>();
  private readonly deps: FlowDeps;
  /** Called once a run succeeded, with its answer and the change's body. */
  onDone: (answer: ChangeAnswer, body: ChangeBody) => void = () => undefined;

  constructor(deps: FlowDeps) {
    this.deps = deps;
  }

  get(): FlowState | null {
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

  private set(state: FlowState | null): void {
    this.state = state;
    for (const l of this.listeners) l();
  }

  async plan(body: ChangeBody): Promise<void> {
    const n = ++this.seq;
    this.set({ body, phase: 'planning', plan: null, deadline: 0, problem: null });
    try {
      const plan = await this.deps.post<Plan>(PLAN_PATH, withAcknowledged(body, this.token));
      if (this.seq !== n) return;
      this.set({ body, phase: 'shown', plan, deadline: planDeadline(this.deps.now(), plan.expires_in_seconds), problem: null });
    } catch (error) {
      if (this.seq !== n) return;
      this.set({ body, phase: 'failed', plan: null, deadline: 0, problem: changeProblem(error, 'plan') });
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
      const answer = await this.deps.post<ChangeAnswer>(RUN_PATH, { plan: shown.plan });
      if (this.seq !== n) return;
      this.set(null);
      this.onDone(answer, f.body);
    } catch (error) {
      if (this.seq !== n) return;
      this.set({ ...f, phase: 'failed', problem: changeProblem(error, 'run') });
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
