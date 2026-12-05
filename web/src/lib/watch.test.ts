import assert from 'node:assert/strict';
import { test } from 'node:test';

import { ApiError, NO_ANSWER } from './api.ts';
import type { EndReason } from './idle.ts';
import { PRESENCE_GAP_MS } from './presence.ts';
import { END_MARGIN_MS, PRESENCE_STORAGE, SessionWatcher, STATE_MS, type Timers, type WatchClient } from './watch.ts';
import type { State } from './wire.ts';

// The page's watch over its sign-in, driven by a fake clock: the program's
// side is a fake that keeps its own deadline, like internal/core/standalone.

const LIMIT_S = 15 * 60;

const settle = async () => {
  for (let i = 0; i < 6; i++) await new Promise((r) => setImmediate(r));
};

class FakeClock implements Timers {
  t = 1_000_000;
  private nextId = 1;
  private tasks = new Map<number, { at: number; fn: () => void; every: number | null }>();
  now = () => this.t;
  setTimeout = (fn: () => void, ms: number) => this.add(fn, ms, null);
  setInterval = (fn: () => void, ms: number) => this.add(fn, ms, ms);
  clearTimeout = (h: unknown) => void this.tasks.delete(h as number);
  clearInterval = (h: unknown) => void this.tasks.delete(h as number);
  private add(fn: () => void, ms: number, every: number | null): number {
    const id = this.nextId++;
    this.tasks.set(id, { at: this.t + Math.max(0, ms), fn, every });
    return id;
  }
  /** Lets time pass, running every timer when it is due. */
  async advance(ms: number): Promise<void> {
    const end = this.t + ms;
    for (;;) {
      let next: [number, { at: number; fn: () => void; every: number | null }] | null = null;
      for (const e of this.tasks) if (e[1].at <= end && (!next || e[1].at < next[1].at)) next = e;
      if (!next) break;
      const [id, task] = next;
      this.t = Math.max(this.t, task.at);
      if (task.every !== null) task.at += task.every;
      else this.tasks.delete(id);
      task.fn();
      await settle();
    }
    this.t = end;
    await settle();
  }
  /** The page's clock jumps (the computer slept): each due timer runs once. */
  async jump(ms: number): Promise<void> {
    this.t += ms;
    for (const [id, task] of [...this.tasks]) {
      if (task.at > this.t) continue;
      if (task.every !== null) task.at = this.t + task.every;
      else this.tasks.delete(id);
      task.fn();
    }
    await settle();
  }
}

type Mode = 'answers' | 'refuses' | 'hangs';

function fakeProgram(clock: FakeClock) {
  let deadline = clock.t + LIMIT_S * 1000;
  let mode: Mode = 'answers';
  const presence: number[] = [];
  const forgotten: number[] = [];
  const reads: number[] = [];
  const ended = new Set<() => void>();
  const client: WatchClient = {
    get: (async (path: string, signal?: AbortSignal) => {
      assert.equal(path, '/api/v1/state');
      reads.push(clock.t);
      if (mode === 'refuses') throw new ApiError(0, { code: NO_ANSWER });
      if (mode === 'hangs') {
        return new Promise((_resolve, reject) => {
          signal?.addEventListener('abort', () => reject(new DOMException('aborted', 'AbortError')));
        });
      }
      const left = Math.max(0, Math.floor((deadline - clock.t) / 1000));
      const state: State = { product: 'p', version: 'v', setup_required: false, signed_in: left > 0, languages: [], idle_remaining_seconds: left };
      return state;
    }) as WatchClient['get'],
    post: (async (path: string) => {
      assert.equal(path, '/api/v1/presence');
      presence.push(clock.t);
      if (mode !== 'answers') throw new ApiError(0, { code: NO_ANSWER });
      deadline = clock.t + LIMIT_S * 1000;
      return undefined;
    }) as WatchClient['post'],
    forgetKey: () => void forgotten.push(clock.t),
    onSignInEnded: (l: () => void) => {
      ended.add(l);
      return () => ended.delete(l);
    },
  };
  return {
    client,
    presence,
    forgotten,
    reads,
    set mode(m: Mode) {
      mode = m;
    },
    get deadline() {
      return deadline;
    },
  };
}

function memoryStorage(initial: Record<string, string> = {}) {
  const m = new Map(Object.entries(initial));
  return {
    map: m,
    storage: { getItem: (k: string) => m.get(k) ?? null, setItem: (k: string, v: string) => void m.set(k, v), removeItem: (k: string) => void m.delete(k) },
  };
}

/** A target whose listeners the test calls itself, as the browser would for the person's own events. */
function fakeTarget() {
  const handlers = new Map<string, (e: { isTrusted: boolean }) => void>();
  const target = {
    addEventListener: (name: string, h: (e: { isTrusted: boolean }) => void) => void handlers.set(name, h),
    removeEventListener: (name: string) => void handlers.delete(name),
    dispatchEvent: () => true,
  } as unknown as EventTarget;
  return { target, person: (name = 'keydown') => handlers.get(name)?.({ isTrusted: true }), handlers };
}

function setup(opts: { stored?: Record<string, string> } = {}) {
  const clock = new FakeClock();
  const program = fakeProgram(clock);
  const store = memoryStorage(opts.stored);
  const t = fakeTarget();
  const ends: Array<{ reason: EndReason; minutes: number | null; at: number }> = [];
  const warnings: Array<number | null> = [];
  const covers: Array<{ covered: boolean; at: number }> = [];
  const limits: Array<number | null> = [];
  const watcher = new SessionWatcher({
    client: program.client,
    timers: clock,
    target: t.target,
    storage: store.storage,
    onEnded: (reason, minutes) => ends.push({ reason, minutes, at: clock.t }),
    onWarn: (left) => warnings.push(left),
    onUnreachable: (covered) => covers.push({ covered, at: clock.t }),
    onLimit: (m) => limits.push(m),
  });
  return { clock, program, store, t, ends, warnings, watcher, covers, limits };
}

test('nobody at the page: no presence report at all over 30 minutes of the page clock, and the sign-in ends at the limit', async () => {
  const { clock, program, ends, watcher, warnings } = setup();
  const start = clock.t;
  watcher.start(true);
  await clock.advance(30 * 60_000);
  assert.deepEqual(program.presence, [], 'nothing reported presence without the person');
  assert.equal(ends.length, 1);
  assert.equal(ends[0]!.reason, 'idle');
  assert.equal(ends[0]!.minutes, 15);
  const after = (ends[0]!.at - start) / 1000;
  assert.ok(after >= LIMIT_S && after <= LIMIT_S + 15, `ended ${after} s after the sign-in`);
  assert.ok(warnings.some((w) => w !== null && w <= 2 * 60_000), 'the page warned before the end');
  assert.equal(program.forgotten.length, 1, 'the page forgot its key');
});

test('the idle limit is told as the answers show it, for the status bar', async () => {
  const { clock, watcher, limits } = setup();
  watcher.start(true);
  await clock.advance(1_000);
  assert.equal(limits[0], 15);
  watcher.stop();
});

test('the person at the page: at most one report a minute, and the sign-in stays', async () => {
  const { clock, program, ends, watcher, t } = setup();
  watcher.start(true);
  for (let i = 0; i < 20 * 60; i++) {
    t.person('pointermove');
    await clock.advance(1_000);
  }
  assert.deepEqual(ends, []);
  assert.ok(program.presence.length >= 19 && program.presence.length <= 20, `${program.presence.length} reports`);
  for (let i = 1; i < program.presence.length; i++) assert.ok(program.presence[i]! - program.presence[i - 1]! >= PRESENCE_GAP_MS);
  watcher.stop();
});

test('the program stops answering: the page ends the sign-in itself past the limit, says so, and forgets its key', async () => {
  const { clock, program, ends, watcher, store } = setup();
  watcher.start(true);
  await clock.advance(2 * 60_000);
  program.mode = 'refuses';
  const deadline = program.deadline;
  await clock.advance(deadline - clock.t - 1_000);
  assert.equal(ends.length, 0, 'nothing ends before the limit');
  await clock.advance(END_MARGIN_MS + 5_000);
  assert.equal(ends.length, 1);
  assert.equal(ends[0]!.reason, 'no_answer');
  assert.ok(ends[0]!.at >= deadline + END_MARGIN_MS && ends[0]!.at <= deadline + END_MARGIN_MS + 2_000, 'a short margin past the limit');
  assert.equal(program.forgotten.length, 1);
  assert.equal(store.map.has(PRESENCE_STORAGE), false);
  assert.deepEqual(program.presence, []);
});

test('a program that hangs counts as not answering', async () => {
  const { clock, program, ends, watcher } = setup();
  watcher.start(true);
  await clock.advance(60_000);
  program.mode = 'hangs';
  await clock.advance(LIMIT_S * 1000 + 30_000);
  assert.equal(ends.length, 1);
  assert.equal(ends[0]!.reason, 'no_answer');
});

test('the page clock jumps 25 minutes (the computer slept): the sign-in ends with the idle reason', async () => {
  const { clock, ends, watcher, program } = setup();
  watcher.start(true);
  await clock.advance(5_000);
  await clock.jump(25 * 60_000);
  await clock.advance(10_000);
  assert.equal(ends.length, 1);
  assert.equal(ends[0]!.reason, 'idle');
  assert.deepEqual(program.presence, []);
});

test('after a reload the last report counts: the first event reports at once, and nothing reports without an event', async () => {
  const clock0 = 1_000_000;
  // The last report was 14.5 minutes before the reload.
  const { clock, program, watcher, t, store, ends } = setup({ stored: { [PRESENCE_STORAGE]: String(clock0 - 14.5 * 60_000) } });
  watcher.start(false);
  await clock.advance(10_000);
  assert.deepEqual(program.presence, [], 'a reload reports nothing by itself');
  t.person('keydown');
  await settle();
  assert.equal(program.presence.length, 1, 'the first event after the reload reports at once');
  assert.equal(store.map.get(PRESENCE_STORAGE), String(clock.t), 'the time of the report is kept');
  assert.deepEqual(ends, []);
  watcher.stop();
});

test('a fresh sign-in counts as a report: the first event waits a minute', async () => {
  const { clock, program, watcher, t, store } = setup({ stored: { [PRESENCE_STORAGE]: '1' } });
  watcher.start(true);
  assert.equal(store.map.get(PRESENCE_STORAGE), String(clock.t));
  t.person('keydown');
  await settle();
  assert.deepEqual(program.presence, []);
  await clock.advance(PRESENCE_GAP_MS);
  t.person('keydown');
  await settle();
  assert.equal(program.presence.length, 1);
  watcher.stop();
});

test('the state is read every 10 seconds, and reading it reports no presence', async () => {
  const { clock, program, watcher } = setup();
  watcher.start(true);
  await settle(); // the first reading answers before any time passes
  await clock.advance(5 * 60_000);
  const gaps = program.reads.slice(1).map((t, i) => t - program.reads[i]!);
  assert.ok(gaps.length >= 29, `${program.reads.length} readings in 5 minutes`);
  for (const g of gaps) assert.ok(g <= STATE_MS, `a gap of ${g} ms in ${JSON.stringify(gaps)}`);
  assert.deepEqual(program.presence, []);
  watcher.stop();
});

test('two readings in a row without an answer cover the page; an answer with the sign-in on removes the cover', async () => {
  const { clock, program, watcher, covers, ends } = setup();
  watcher.start(true);
  await clock.advance(30_000);
  program.mode = 'refuses';
  await clock.advance(STATE_MS + 500);
  assert.equal(covers.length, 0, 'one reading without an answer covers nothing');
  await clock.advance(STATE_MS);
  assert.equal(covers.length, 1);
  assert.equal(covers[0]!.covered, true);
  assert.ok(covers[0]!.at - 30_000 - 1_000_000 <= 2 * STATE_MS + 500, 'within two readings');
  program.mode = 'answers';
  await clock.advance(STATE_MS);
  assert.deepEqual(covers.map((c) => c.covered), [true, false], 'the cover goes when the program answers again');
  assert.deepEqual(ends, [], 'the sign-in was still on, so nothing ended');
  watcher.stop();
});

test('a program that hangs covers the page too', async () => {
  const { clock, program, watcher, covers } = setup();
  watcher.start(true);
  await clock.advance(20_000);
  program.mode = 'hangs';
  await clock.advance(3 * STATE_MS);
  assert.equal(covers.at(-1)?.covered, true);
  watcher.stop();
  assert.equal(covers.at(-1)?.covered, false, 'stopping the watch removes the cover');
});
