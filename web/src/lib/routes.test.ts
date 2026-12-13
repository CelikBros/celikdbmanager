import assert from 'node:assert/strict';
import { test } from 'node:test';

import { connectionRest, transferRead, unansweredOf, waitsForAnswer } from './routes.ts';

const BASE = '/api/v1/connections/c1';

test('the part of a path under one connection', () => {
  assert.equal(connectionRest(`${BASE}/tables/plan`), 'tables/plan');
  assert.equal(connectionRest('/api/v1/connections'), null);
  assert.equal(connectionRest(BASE), null);
  assert.equal(connectionRest('/api/v1/drivers'), null);
});

test('only reads the page shows by itself may wait for an answer', () => {
  for (const r of ['list', 'describe', 'kinds', 'outline', 'facts', 'section', 'read', 'count', 'tables/form', 'tables/describe', 'definitions/kinds', 'definitions/read']) {
    assert.ok(waitsForAnswer('POST', `${BASE}/${r}`), r);
  }
  assert.ok(waitsForAnswer('GET', '/api/v1/connections'));
  assert.ok(waitsForAnswer('GET', '/api/v1/drivers'));
  assert.ok(waitsForAnswer('GET', '/api/v1/texts/tr'));
  assert.ok(waitsForAnswer('GET', `${BASE}/activity`));
  for (const r of ['open', 'close', 'consoles', 'consoles/k/run', 'consoles/k/stop', 'activity/stop', 'changes/plan', 'changes/run', 'tables/plan', 'tables/run', 'definitions/plan', 'definitions/run']) {
    assert.ok(!waitsForAnswer('POST', `${BASE}/${r}`), r);
  }
  // The check before a change never waits: it must not go later by itself.
  assert.ok(!waitsForAnswer('GET', BASE));
  assert.ok(!waitsForAnswer('GET', `${BASE}/consoles/k`));
  assert.ok(!waitsForAnswer('DELETE', `${BASE}/consoles/k`));
  assert.ok(!waitsForAnswer('GET', '/api/v1/state'), 'the watch\'s own reading is not the screens\'');
  for (const p of ['/api/v1/connections', '/api/v1/connections/test', '/api/v1/presence', '/api/v1/sign-out', '/api/v1/password']) {
    assert.ok(!waitsForAnswer('POST', p), p);
  }
  assert.ok(!waitsForAnswer('PUT', BASE));
  assert.ok(!waitsForAnswer('DELETE', BASE));
});

test('what a request sent without an answer may have done', () => {
  assert.equal(unansweredOf('GET', '/api/v1/connections'), 'nothing');
  assert.equal(unansweredOf('GET', `${BASE}/consoles/k`), 'nothing');
  assert.equal(unansweredOf('POST', '/api/v1/connections/test'), 'nothing');
  for (const r of ['read', 'list', 'tables/describe', 'changes/plan', 'tables/plan', 'definitions/plan']) assert.equal(unansweredOf('POST', `${BASE}/${r}`), 'nothing', r);
  for (const r of ['changes/run', 'tables/run', 'definitions/run', 'consoles/k/run']) assert.equal(unansweredOf('POST', `${BASE}/${r}`), 'run', r);
  for (const [m, p] of [
    ['POST', '/api/v1/connections'],
    ['PUT', BASE],
    ['DELETE', BASE],
    ['POST', `${BASE}/open`],
    ['POST', `${BASE}/close`],
    ['POST', `${BASE}/consoles`],
    ['POST', `${BASE}/consoles/k/stop`],
    ['DELETE', `${BASE}/consoles/k`],
    ['POST', `${BASE}/activity/stop`],
    ['POST', '/api/v1/sign-out'],
  ] as const) {
    assert.equal(unansweredOf(m, p), 'done', `${m} ${p}`);
  }
});

const JOB = '/api/v1/transfers/0123456789abcdef0123456789abcdef';

test('the reads of exports and imports wait for an answer; nothing else of them does', () => {
  assert.ok(waitsForAnswer('GET', '/api/v1/transfers'));
  assert.ok(waitsForAnswer('GET', '/api/v1/transfers/forms'));
  assert.ok(waitsForAnswer('GET', JOB));
  assert.ok(transferRead('GET', JOB));
  // The file is fetched when the person asks: it never goes later by itself.
  assert.ok(!waitsForAnswer('GET', `${JOB}/file`));
  assert.ok(!transferRead('GET', `${JOB}/file`));
  // Not a job's identifier: not a read of the page's own.
  assert.ok(!waitsForAnswer('GET', '/api/v1/transfers/not-a-job'));
  assert.ok(!waitsForAnswer('GET', '/api/v1/transfers/0123456789ABCDEF0123456789ABCDEF'));
  for (const [m, p] of [
    ['POST', `${BASE}/exports`],
    ['POST', `${BASE}/imports`],
    ['PUT', `${JOB}/file`],
    ['POST', `${JOB}/run`],
    ['POST', `${JOB}/cancel`],
    ['DELETE', JOB],
    ['POST', '/api/v1/transfers'],
  ] as const) {
    assert.ok(!waitsForAnswer(m, p), `${m} ${p}`);
    assert.ok(!transferRead(m, p), `${m} ${p}`);
  }
});

test('an export started or an import run without an answer may have run; the other transfer requests may have been done', () => {
  assert.equal(unansweredOf('POST', `${BASE}/exports`), 'run');
  assert.equal(unansweredOf('POST', `${JOB}/run`), 'run');
  assert.equal(unansweredOf('POST', `${BASE}/imports`), 'done');
  assert.equal(unansweredOf('PUT', `${JOB}/file`), 'done');
  assert.equal(unansweredOf('POST', `${JOB}/cancel`), 'done');
  assert.equal(unansweredOf('DELETE', JOB), 'done');
  assert.equal(unansweredOf('GET', JOB), 'nothing');
  assert.equal(unansweredOf('GET', `${JOB}/file`), 'nothing');
  assert.equal(unansweredOf('GET', '/api/v1/transfers'), 'nothing');
});