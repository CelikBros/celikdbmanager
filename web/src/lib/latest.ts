// An answer belongs to the question it was asked for. A screen that asks again
// (another page, another filter, another sort, changed fields) must never
// show an earlier question's answer, nor its failure, under the later
// question's label, whatever order the answers arrive in.
//
// Latest numbers the questions of one kind. ask() returns the answer only if
// no other question of that kind was asked since; otherwise null, and the
// caller drops it. The key says what was asked, so that what is kept can be
// compared with what the screen now names (shownFor).

export type Outcome<T> = { key: string; ok: true; value: T } | { key: string; ok: false; error: unknown };

export class Latest {
  private n = 0;

  /** Forgets every question asked so far: their answers will be dropped. */
  drop(): void {
    this.n++;
  }

  /**
   * Asks: runs work and returns its outcome, or null when another question was
   * asked (or drop() called) before it ended. An AbortError is dropped too.
   */
  async ask<T>(key: string, work: () => Promise<T>): Promise<Outcome<T> | null> {
    const mine = ++this.n;
    try {
      const value = await work();
      return mine === this.n ? { key, ok: true, value } : null;
    } catch (error) {
      if (mine !== this.n) return null;
      if (error instanceof DOMException && error.name === 'AbortError') return null;
      return { key, ok: false, error };
    }
  }
}

/** The kept answer, if it is the answer to the question the screen names now. */
export function shownFor<T extends { key: string }>(kept: T | null, key: string): T | null {
  return kept !== null && kept.key === key ? kept : null;
}

/** A stable key for a question made of plain values. */
export function keyOf(question: unknown): string {
  return JSON.stringify(question);
}
