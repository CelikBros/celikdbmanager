import assert from 'node:assert/strict';
import { test } from 'node:test';

import { listenForPerson, PRESENCE_EVENTS, PRESENCE_GAP_MS, PresenceReporter } from './presence.ts';

function setup() {
  let now = 1_000_000;
  const sent: number[] = [];
  const reporter = new PresenceReporter(async () => {
    sent.push(now);
  }, () => now);
  return {
    reporter,
    sent,
    advance: (ms: number) => {
      now += ms;
    },
  };
}

const settle = () => new Promise((resolve) => setImmediate(resolve));

test('the first report waits a minute after the sign-in, which itself started the limit', async () => {
  const { reporter, sent, advance } = setup();
  reporter.started();
  assert.equal(reporter.onEvent({ isTrusted: true }), false);
  advance(PRESENCE_GAP_MS - 1);
  assert.equal(reporter.onEvent({ isTrusted: true }), false);
  advance(1);
  assert.equal(reporter.onEvent({ isTrusted: true }), true);
  await settle();
  assert.equal(sent.length, 1);
});

test('at most one report a minute, however many events', async () => {
  const { reporter, sent, advance } = setup();
  reporter.started();
  advance(PRESENCE_GAP_MS);
  for (let i = 0; i < 600; i++) {
    reporter.onEvent({ isTrusted: true });
    await settle();
    advance(1_000); // ten minutes of an event every second
  }
  assert.equal(sent.length, 10);
  for (let i = 1; i < sent.length; i++) assert.ok(sent[i]! - sent[i - 1]! >= PRESENCE_GAP_MS);
});

test('an event a script made is not the person', async () => {
  const { reporter, sent, advance } = setup();
  reporter.started();
  advance(10 * PRESENCE_GAP_MS);
  assert.equal(reporter.onEvent({ isTrusted: false }), false);
  await settle();
  assert.equal(sent.length, 0);
});

test('nothing is sent without an event: no timer, no retry', async () => {
  const { reporter, sent, advance } = setup();
  reporter.started();
  advance(PRESENCE_GAP_MS);
  const failing = new PresenceReporter(async () => {
    sent.push(-1);
    throw new Error('refused');
  }, () => 5 * PRESENCE_GAP_MS);
  failing.started(0);
  assert.equal(failing.onEvent({ isTrusted: true }), true);
  await settle();
  await new Promise((resolve) => setTimeout(resolve, 50));
  assert.deepEqual(sent, [-1], 'a failed report is not repeated by itself');
});

test('a report is not sent while one is on its way, nor after stop', async () => {
  let release: () => void = () => undefined;
  let calls = 0;
  let now = 10 * PRESENCE_GAP_MS;
  const reporter = new PresenceReporter(
    () =>
      new Promise<void>((resolve) => {
        calls++;
        release = resolve;
      }),
    () => now,
  );
  reporter.started(0);
  assert.equal(reporter.onEvent({ isTrusted: true }), true);
  now += 2 * PRESENCE_GAP_MS;
  assert.equal(reporter.onEvent({ isTrusted: true }), false);
  release();
  await settle();
  reporter.stop();
  now += 2 * PRESENCE_GAP_MS;
  assert.equal(reporter.onEvent({ isTrusted: true }), false);
  assert.equal(calls, 1);
});

// Exactly these, and no other: an event that the browser also fires when the
// person does nothing (pointerover, pointerenter, mouseover under a still
// pointer as a refreshing list moves beneath it; focus, scroll, resize,
// visibilitychange) would keep an unattended window signed in.
const PERSON_ONLY = ['pointerdown', 'pointermove', 'keydown', 'touchstart', 'wheel'];

test('the page listens to exactly the events the person makes', () => {
  const added: string[] = [];
  const removed: string[] = [];
  const target = {
    addEventListener: (name: string) => added.push(name),
    removeEventListener: (name: string) => removed.push(name),
    dispatchEvent: () => true,
  } as unknown as EventTarget;
  const stop = listenForPerson(target, new PresenceReporter(async () => undefined));
  assert.deepEqual([...PRESENCE_EVENTS], PERSON_ONLY);
  assert.deepEqual(added, PERSON_ONLY);
  stop();
  assert.deepEqual(removed, added);
});
