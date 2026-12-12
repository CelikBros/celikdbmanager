import assert from 'node:assert/strict';
import { test } from 'node:test';

import {
  ACTIVITY_GAP_MS,
  ACTIVITY_MAX,
  DoorClock,
  END_GRACE_MS,
  endCause,
  endReason,
  readClock,
  readPanelUser,
  WARN_MS,
  warningText,
  warnMinutes,
  type ClockRead,
  type DoorClockAnswer,
  type EndCause,
  type WarnKind,
} from './doorClock.ts';
import type { Timers } from './watch.ts';

// The panel way's clock, driven with a fake clock: the count, the warning
// two minutes before the end, the zero, the activity call at most once a
// minute and at once under the warning.

class FakeTimers implements Timers {
  t = 1_000_000;
  private seq = 0;
  private jobs = new Map<number, { at: number; every: number | null; fn: () => void }>();
  now = () => this.t;
  setTimeout = (fn: () => void, ms: number) => this.add(fn, ms, null);
  clearTimeout = (h: unknown) => void this.jobs.delete(h as number);
  setInterval = (fn: () => void, ms: number) => this.add(fn, ms, ms);
  clearInterval = (h: unknown) => void this.jobs.delete(h as number);
  private add(fn: () => void, ms: number, every: number | null): number {
    const id = ++this.seq;
    this.jobs.set(id, { at: this.t + ms, every, fn });
    return id;
  }
  /** Moves the clock on by ms, running what falls due, and lets promises settle after each. */
  async advance(ms: number): Promise<void> {
    const end = this.t + ms;
    for (;;) {
      let next: [number, { at: number; every: number | null; fn: () => void }] | null = null;
      for (const e of this.jobs) if (e[1].at <= end && (!next || e[1].at < next[1].at)) next = e;
      if (!next) break;
      this.t = next[1].at;
      if (next[1].every === null) this.jobs.delete(next[0]);
      else next[1].at += next[1].every;
      next[1].fn();
      await settle();
    }
    this.t = end;
    await settle();
  }
}

async function settle(): Promise<void> {
  for (let i = 0; i < 10; i++) await Promise.resolve();
}

const answer = (idle: number, life = 43_200, minutes = 28): DoorClockAnswer => ({ idle_seconds_left: idle, idle_minutes: minutes, life_seconds_left: life });
const answer150 = () => answer(150);
const person = (target: EventTarget) => {
  const e = new Event('pointermove');
  Object.defineProperty(e, 'isTrusted', { value: true });
  target.dispatchEvent(e);
};

function setup(o: { idle?: number; life?: number; busy?: () => boolean } = {}) {
  const timers = new FakeTimers();
  const target = new EventTarget();
  const calls = { state: 0, activity: 0, zero: 0 };
  const warns: Array<number | null> = [];
  const kinds: WarnKind[] = [];
  const causes: EndCause[] = [];
  const minutes: number[] = [];
  let doorIdleEnd = timers.t + (o.idle ?? 1680) * 1000;
  const lifeEnd = timers.t + (o.life ?? 43_200) * 1000;
  /** What the door answers: by default its own clock; a test may replace it. */
  const door: { state: () => ClockRead | Promise<ClockRead>; activity: () => ClockRead } = {
    state: () => ({ kind: 'clock', clock: answer(Math.max(0, (doorIdleEnd - timers.t) / 1000), (lifeEnd - timers.t) / 1000) }),
    activity: () => {
      doorIdleEnd = timers.t + 1680 * 1000;
      return { kind: 'clock', clock: answer(1680, (lifeEnd - timers.t) / 1000) };
    },
  };
  const clock = new DoorClock({
    timers,
    target,
    readState: async () => {
      calls.state += 1;
      return door.state();
    },
    sendActivity: async () => {
      calls.activity += 1;
      return door.activity();
    },
    busy: o.busy ?? (() => false),
    onWarn: (l, k) => {
      warns.push(l);
      kinds.push(k);
    },
    onMinutes: (m) => minutes.push(m),
    onZero: (cause) => {
      calls.zero += 1;
      causes.push(cause);
    },
  });
  clock.start(answer(o.idle ?? 1680, o.life ?? 43_200));
  const warning = () => warns.length > 0 && warns[warns.length - 1] !== null;
  return { timers, target, calls, warns, kinds, causes, minutes, door, clock, warning };
}

test('the door\'s answer is taken only when whole', () => {
  assert.deepEqual(readClock({ idle_seconds_left: 10, idle_minutes: 28.9, life_seconds_left: 5 }), answer(10, 5, 28));
  for (const bad of [null, [], {}, { idle_seconds_left: 1, idle_minutes: 1 }, { idle_seconds_left: -1, idle_minutes: 1, life_seconds_left: 1 }, { idle_seconds_left: '1', idle_minutes: 1, life_seconds_left: 1 }, { idle_seconds_left: Infinity, idle_minutes: 1, life_seconds_left: 1 }]) {
    assert.equal(readClock(bad), null, JSON.stringify(bad));
  }
});

test('the count runs on the page\'s clock; nothing is read and nothing sent while nobody acts, until two minutes before the end', async () => {
  const s = setup({ idle: 300 });
  assert.deepEqual(s.minutes, [28]);
  assert.equal(s.clock.ends(), s.timers.t + 300_000);
  await s.timers.advance(300_000 - WARN_MS - 1_000);
  assert.deepEqual(s.calls, { state: 0, activity: 0, zero: 0 });
  assert.equal(s.warning(), false);
  // Two minutes before the end: the state is read again; it still says so: the warning.
  await s.timers.advance(2_000);
  assert.equal(s.calls.state, 1);
  assert.equal(s.warning(), true);
  assert.ok((s.warns[s.warns.length - 1] ?? 0) <= WARN_MS);
  // The countdown goes on without more reads.
  await s.timers.advance(10_000);
  assert.equal(s.calls.state, 1);
  s.clock.stop();
});

test('a state that gives more time moves the end, and the warning waits for it', async () => {
  const s = setup({ idle: 300 });
  s.door.state = () => ({ kind: 'clock', clock: answer(600) });
  await s.timers.advance(300_000 - WARN_MS + 1_000);
  assert.equal(s.calls.state, 1);
  assert.equal(s.warning(), false);
  s.door.state = () => ({ kind: 'clock', clock: answer(100) });
  await s.timers.advance(600_000 - WARN_MS);
  assert.equal(s.calls.state, 2, 'read again two minutes before the new end');
  assert.equal(s.warning(), true);
  s.clock.stop();
});

test('a failed read before the warning shows it from the page\'s own count', async () => {
  const s = setup({ idle: 300 });
  s.door.state = () => ({ kind: 'failed' });
  await s.timers.advance(300_000 - WARN_MS + 1_000);
  assert.equal(s.warning(), true);
  s.clock.stop();
});

test('activity: after the person\'s input, at most once a minute; at once under the warning; its answer takes the warning away', async () => {
  const s = setup({ idle: 600 });
  // The window's opening counted as use: an input in the first minute sends nothing.
  person(s.target);
  await settle();
  assert.equal(s.calls.activity, 0);
  await s.timers.advance(ACTIVITY_GAP_MS);
  person(s.target);
  person(s.target);
  await settle();
  assert.equal(s.calls.activity, 1, 'one call for two inputs');
  await s.timers.advance(30_000);
  person(s.target);
  await settle();
  assert.equal(s.calls.activity, 1, 'within a minute of the last');
  // Nobody acts until the warning.
  await s.timers.advance(1680_000 - WARN_MS - 30_000 + 1_000);
  assert.equal(s.warning(), true);
  const before = s.calls.activity;
  person(s.target);
  await settle();
  assert.equal(s.calls.activity, before + 1, 'at once under the warning');
  assert.equal(s.warning(), false, 'the activity\'s answer took it away');
  s.clock.stop();
});

test('under the warning, input sends activity at once even within a minute of the last call', async () => {
  // A window of 150 seconds: the warning comes 30 seconds after the opening,
  // which counted as use; an input then is within the minute.
  const s = setup({ idle: 150 });
  await s.timers.advance(150_000 - WARN_MS + 1_000);
  assert.equal(s.warning(), true);
  person(s.target);
  await settle();
  assert.equal(s.calls.activity, 1, 'at once');
  assert.equal(s.warning(), false);
  s.clock.stop();
});

test('under the warning, input while an activity call is under way sends no second one', async () => {
  const s = setup({ idle: 150 });
  await s.timers.advance(150_000 - WARN_MS + 1_000);
  assert.equal(s.warning(), true);
  // The door answers only when the test says so.
  let answer: (r: ClockRead) => void = () => undefined;
  const pending = new Promise<ClockRead>((r) => (answer = r));
  s.door.activity = () => pending as unknown as ClockRead;
  person(s.target);
  await settle();
  person(s.target);
  person(s.target);
  await settle();
  assert.equal(s.calls.activity, 1, 'one call while it is under way');
  answer({ kind: 'clock', clock: answer150() });
  await settle();
  assert.equal(s.warning(), false, 'its answer took the warning away');
  person(s.target);
  await settle();
  assert.equal(s.calls.activity, 1, 'and the minute applies again');
  s.clock.stop();
});

test('a burst of input sends at most ACTIVITY_MAX activity calls in any minute, under the warning too (the door takes ten)', async () => {
  // Under the life warning the activity's answer never takes the warning
  // away, so every input would send at once but for the bound.
  const s = setup({ idle: 1680, life: 400 });
  await s.timers.advance(400_000 - WARN_MS + 1_000);
  assert.equal(s.warning(), true);
  const times: number[] = [];
  const counted = s.door.activity;
  s.door.activity = () => {
    times.push(s.timers.t);
    return counted();
  };
  for (let i = 0; i < 200; i++) {
    person(s.target);
    await settle();
    if (i % 10 === 9) await s.timers.advance(1_000);
  }
  assert.ok(ACTIVITY_MAX <= 10);
  assert.ok(times.length > 0);
  for (const at of times) {
    const inMinute = times.filter((t) => t >= at && t < at + 60_000).length;
    assert.ok(inMinute <= ACTIVITY_MAX, `${inMinute} calls in the minute from ${at}`);
  }
  assert.equal(times.length, ACTIVITY_MAX, 'twenty seconds of input: the bound, and no more');
  // A minute later the bound gives room again.
  await s.timers.advance(60_000);
  person(s.target);
  await settle();
  assert.equal(times.length, ACTIVITY_MAX + 1);
  s.clock.stop();
});

test('the panel user is taken from the door\'s state object as text, only when it names one', () => {
  assert.equal(readPanelUser({ idle_seconds_left: 1, panel_user: 'ayşe <b>&amp;' }), 'ayşe <b>&amp;');
  for (const bad of [null, [], {}, { panel_user: '' }, { panel_user: '  ' }, { panel_user: 7 }, { panel_user: 'x'.repeat(257) }]) {
    assert.equal(readPanelUser(bad), null, JSON.stringify(bad));
  }
});

test('the page\'s own reads and timers never send activity, and an event that is not the person\'s does not either', async () => {
  const s = setup({ idle: 300 });
  await s.timers.advance(ACTIVITY_GAP_MS * 2);
  s.target.dispatchEvent(new Event('pointermove'));
  await s.timers.advance(300_000);
  assert.equal(s.calls.activity, 0);
  s.clock.stop();
});

test('a failed activity call is ignored', async () => {
  const s = setup({ idle: 300 });
  s.door.activity = () => ({ kind: 'failed' });
  await s.timers.advance(ACTIVITY_GAP_MS);
  person(s.target);
  await settle();
  assert.equal(s.calls.activity, 1);
  assert.equal(s.calls.zero, 0);
  assert.equal(s.clock.ends(), s.timers.t + 240_000, 'the count is unchanged');
  s.clock.stop();
});

test('at zero, with nothing under way, the state is read once: a refusal followed stops the clock; no answer ends the window', async () => {
  const followed = setup({ idle: 200 });
  followed.door.state = () => ({ kind: 'failed' });
  await followed.timers.advance(200_000 - WARN_MS + 1_000);
  followed.door.state = () => ({ kind: 'followed' });
  await followed.timers.advance(WARN_MS);
  assert.equal(followed.calls.state, 2);
  assert.equal(followed.calls.zero, 0, 'the door\'s page, not the page\'s own end');
  await followed.timers.advance(10_000);
  assert.equal(followed.calls.state, 2, 'stopped');

  const silent = setup({ idle: 200 });
  silent.door.state = () => ({ kind: 'failed' });
  await silent.timers.advance(200_000 + 1_000);
  assert.equal(silent.calls.zero, 1);
  assert.equal(silent.warning(), false);
  await silent.timers.advance(10_000);
  assert.equal(silent.calls.zero, 1, 'once');
});

test('at zero, a request under way is waited for', async () => {
  let busy = true;
  const s = setup({ idle: 200, busy: () => busy });
  s.door.state = () => ({ kind: 'failed' });
  await s.timers.advance(200_000 + 5_000);
  assert.equal(s.calls.zero, 0);
  assert.equal(s.calls.state, 1, 'only the warning\'s read');
  busy = false;
  await s.timers.advance(1_000);
  assert.equal(s.calls.state, 2);
  assert.equal(s.calls.zero, 1);
});

test('past its zero by the grace, the page ends the window even while a state read has not answered', async () => {
  assert.equal(END_GRACE_MS, 30_000);
  // The read made at the warning never answers: the page's own end still comes.
  const s = setup({ idle: 200 });
  s.door.state = () => new Promise<ClockRead>(() => undefined);
  await s.timers.advance(200_000 + END_GRACE_MS - 1_000);
  assert.equal(s.calls.state, 1, 'the warning\'s read, never answered');
  assert.equal(s.calls.zero, 0, 'within the grace the read is still waited for');
  await s.timers.advance(1_000);
  assert.equal(s.calls.zero, 1);
  assert.deepEqual(s.causes, ['unknown'], 'nothing of the door\'s said why');
  await s.timers.advance(3_600_000);
  assert.equal(s.calls.zero, 1, 'once, and nothing more is read');
  assert.equal(s.calls.state, 1);
});

test('past its zero by the grace, the page ends the window even while a request of the screens has not ended', async () => {
  const s = setup({ idle: 200, busy: () => true });
  s.door.state = () => ({ kind: 'failed' });
  await s.timers.advance(200_000 + END_GRACE_MS - 1_000);
  assert.equal(s.calls.zero, 0, 'within the grace the request is still waited for');
  await s.timers.advance(1_000);
  assert.equal(s.calls.zero, 1);
  await s.timers.advance(3_600_000);
  assert.equal(s.calls.zero, 1);
});

test('a slow read that answers within the grace is taken as before', async () => {
  // At zero the state is read; it answers after ten seconds with time again: the window goes on.
  let answerIn: ((r: ClockRead) => void) | null = null;
  const more = setup({ idle: 200 });
  more.door.state = () => ({ kind: 'failed' });
  await more.timers.advance(200_000 - 1_000);
  more.door.state = () => new Promise<ClockRead>((resolve) => (answerIn = resolve));
  await more.timers.advance(2_000);
  assert.equal(more.calls.state, 2, 'the zero\'s read is under way');
  await more.timers.advance(10_000);
  answerIn!({ kind: 'clock', clock: answer(500) });
  await settle();
  await more.timers.advance(END_GRACE_MS);
  assert.equal(more.calls.zero, 0, 'the door gave time again');
  assert.equal(more.warning(), false);
  more.clock.stop();

  // It answers after ten seconds that no idle time is left: the page ends it then, saying why.
  const over = setup({ idle: 200 });
  over.door.state = () => ({ kind: 'failed' });
  await over.timers.advance(200_000 - 1_000);
  over.door.state = () => new Promise<ClockRead>((resolve) => (answerIn = resolve));
  await over.timers.advance(2_000);
  await over.timers.advance(10_000);
  assert.equal(over.calls.zero, 0);
  answerIn!({ kind: 'clock', clock: answer(0) });
  await settle();
  assert.equal(over.calls.zero, 1);
  assert.deepEqual(over.causes, ['idle']);

  // A request of the screens that ends twenty seconds past zero is waited for, then the state is read as before.
  let busy = true;
  const waited = setup({ idle: 200, busy: () => busy });
  await waited.timers.advance(200_000 + 20_000);
  assert.equal(waited.calls.zero, 0);
  busy = false;
  await waited.timers.advance(1_000);
  assert.equal(waited.calls.zero, 1);
  assert.deepEqual(waited.causes, ['idle'], 'read, and the door\'s state said why');
});

test('at zero, a state that gives time again goes on', async () => {
  const s = setup({ idle: 200 });
  s.door.state = () => ({ kind: 'failed' });
  await s.timers.advance(200_000 - 1_000);
  s.door.state = () => ({ kind: 'clock', clock: answer(500) });
  await s.timers.advance(2_000);
  assert.equal(s.calls.zero, 0);
  assert.equal(s.warning(), false);
  s.clock.stop();
});

test('the life end is counted and treated as the idle end\'s zero, whatever the use', async () => {
  const s = setup({ idle: 1680, life: 400 });
  assert.equal(s.clock.ends(), s.timers.t + 400_000);
  s.door.state = () => ({ kind: 'failed' });
  for (let i = 0; i < 6; i++) {
    await s.timers.advance(ACTIVITY_GAP_MS);
    person(s.target);
    await settle();
  }
  assert.equal(s.clock.ends() - s.timers.t <= 400_000 - 6 * ACTIVITY_GAP_MS, true, 'activity moves the idle end, not the life end');
  await s.timers.advance(400_000);
  assert.equal(s.calls.zero, 1);
  assert.deepEqual(s.causes, ['unknown'], 'the door did not say why: the page does not say it either');
});

test('the warning says which end comes: the idle end, which input moves, or the life, which nothing moves', async () => {
  const idle = setup({ idle: 300, life: 43_200 });
  await idle.timers.advance(300_000 - WARN_MS + 1_000);
  assert.equal(idle.warning(), true);
  assert.equal(idle.kinds[idle.kinds.length - 1], 'idle');
  idle.clock.stop();

  const life = setup({ idle: 1680, life: 300 });
  await life.timers.advance(300_000 - WARN_MS + 1_000);
  assert.equal(life.warning(), true);
  assert.equal(life.kinds[life.kinds.length - 1], 'life');
  // Input under the life warning moves the idle end only: the warning stays, about the life.
  person(life.target);
  await settle();
  assert.equal(life.calls.activity, 1);
  assert.equal(life.warning(), true);
  await life.timers.advance(1_000);
  assert.equal(life.kinds[life.kinds.length - 1], 'life');
  life.clock.stop();

  // The idle end first, then input moves it past the life end, which is
  // within the two minutes too: the warning stays, now about the life.
  const turn = setup({ idle: 150, life: 151 });
  await turn.timers.advance(150_000 - WARN_MS + 1_000);
  assert.equal(turn.kinds[turn.kinds.length - 1], 'idle');
  person(turn.target);
  await settle();
  await turn.timers.advance(1_000);
  assert.equal(turn.warning(), true);
  assert.equal(turn.kinds[turn.kinds.length - 1], 'life');
  turn.clock.stop();
});

test('at zero the page says why only when the door\'s state says so', async () => {
  const byIdle = setup({ idle: 200 });
  await byIdle.timers.advance(200_000 + 1_000);
  assert.deepEqual(byIdle.causes, ['idle'], 'the door\'s state: no idle time left');

  const byLife = setup({ idle: 1680, life: 200 });
  await byLife.timers.advance(200_000 + 1_000);
  assert.deepEqual(byLife.causes, ['life'], 'the door\'s state: no life left');

  const silent = setup({ idle: 200 });
  silent.door.state = () => ({ kind: 'failed' });
  await silent.timers.advance(200_000 + 1_000);
  assert.deepEqual(silent.causes, ['unknown'], 'no answer of the door\'s: no cause');
});

test('the cause of an end: only the door\'s own clock with no time left names one', () => {
  const clock = (idle: number, life: number): ClockRead => ({ kind: 'clock', clock: answer(idle, life) });
  assert.equal(endCause(clock(0, 500)), 'idle');
  assert.equal(endCause(clock(500, 0)), 'life');
  assert.equal(endCause(clock(0, 0)), 'life', 'the life is over whatever the use');
  assert.equal(endCause(clock(10, 500)), 'unknown', 'time still left: the door did not say it is over');
  assert.equal(endCause({ kind: 'failed' }), 'unknown', 'a hold, an unmarked answer, no answer');
  assert.equal(endCause({ kind: 'followed' }), null, 'the door\'s page shows');
  assert.equal(endReason('idle'), 'idle');
  assert.equal(endReason('life'), 'life');
  assert.equal(endReason('unknown'), 'ended');
  assert.equal(warnMinutes(120_000), 2);
  assert.equal(warnMinutes(61_000), 2);
  assert.equal(warnMinutes(60_000), 1);
  assert.equal(warnMinutes(0), 1);
  assert.deepEqual(warningText(null), { key: 'idle.warning' }, 'the idle end: input keeps the window open');
  assert.deepEqual(warningText(2), { key: 'panel.life.warning', minutes: 2 }, 'the life: nothing keeps it open');
});
