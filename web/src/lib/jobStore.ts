// The jobs this page has seen (exports and imports, lib/transfer.ts), each as
// its last reading: the one place every tab of a job and the jobs list read
// from, so that a job looks the same wherever it is shown. Every reading,
// wherever it came from (a tab's own read, an action's answer, the list),
// goes through seen(); the reading before it decides whether the tree reads
// the database again (lib/transfer.ts, treeAfter): an import seen running
// that has ended re-reads its database's part of the tree, whether or not a
// tab of it is open.
//
// The store holds no timer and sends nothing: the window reads the jobs that
// work (due()) on its own clock, and reading extends nothing (only POST
// /presence does).

import { treeAfter, working, type Job } from './transfer.ts';

export interface Held {
  job: Job;
  /** When the reading was taken (the clock's milliseconds). */
  at: number;
  /**
   * When it was asked for, in the store's own count (ask()): a reading asked
   * after a mark was taken was answered after it. 0 when not said.
   */
  asked: number;
}

export class JobStore {
  private readonly held = new Map<string, Held>();
  /** Jobs the program said it no longer has (removed, or their time passed). */
  private readonly lost = new Set<string>();
  private readonly listeners = new Set<() => void>();
  private version = 0;
  private asks = 0;

  private readonly onTree: (job: Job) => void;
  private readonly now: () => number;

  constructor(onTree: (job: Job) => void, now: () => number = () => Date.now()) {
    this.onTree = onTree;
    this.now = now;
  }

  /** The last reading of a job; null when none was taken, or it is gone. */
  get(id: string): Held | null {
    return this.held.get(id) ?? null;
  }

  /** Whether the program said it has no such job (any more). */
  gone(id: string): boolean {
    return this.lost.has(id);
  }

  /** A number that changes with every change of the store. */
  stamp(): number {
    return this.version;
  }

  /**
   * A mark in the order requests are asked in: taken just before a reading
   * (or an action whose answer is a reading) is sent, and given to seen() with
   * its answer. A mark taken at a moment (a stop) tells the readings asked
   * after it from those asked before. The JSON of a job carries nothing that
   * orders two readings (its times are whole seconds), so the store never
   * orders readings by their answers: the last answer seen is held.
   */
  ask(): number {
    this.asks += 1;
    return this.asks;
  }

  /** One reading of a job; asked: its mark (ask()), 0 when not said. */
  seen(job: Job, asked = 0): void {
    const before = this.held.get(job.id)?.job;
    this.held.set(job.id, { job, at: this.now(), asked });
    this.lost.delete(job.id);
    if (treeAfter(before, job)) this.onTree(job);
    this.changed();
  }

  /**
   * The list of every job of the sign-in: each one seen, and those held here
   * that the list no longer names are gone (removed, or their time passed).
   */
  seenAll(jobs: Job[], asked = 0): void {
    const named = new Set(jobs.map((j) => j.id));
    for (const j of jobs) {
      const before = this.held.get(j.id)?.job;
      this.held.set(j.id, { job: j, at: this.now(), asked });
      this.lost.delete(j.id);
      if (treeAfter(before, j)) this.onTree(j);
    }
    for (const id of [...this.held.keys()]) {
      if (named.has(id)) continue;
      this.held.delete(id);
      this.lost.add(id);
    }
    this.changed();
  }

  /** The program said it has no such job. */
  forget(id: string): void {
    this.held.delete(id);
    this.lost.add(id);
    this.changed();
  }

  /** The jobs that work on the server and were last read at least olderMs ago: the window reads them again. */
  due(olderMs: number): string[] {
    const at = this.now();
    return [...this.held.values()].filter((h) => working(h.job) && at - h.at >= olderMs).map((h) => h.job.id);
  }

  /** Every job held, the newest first. */
  list(): Job[] {
    return [...this.held.values()].map((h) => h.job).sort((a, b) => (a.created < b.created ? 1 : a.created > b.created ? -1 : 0));
  }

  subscribe(fn: () => void): () => void {
    this.listeners.add(fn);
    return () => this.listeners.delete(fn);
  }

  private changed(): void {
    this.version += 1;
    for (const fn of this.listeners) fn();
  }
}
