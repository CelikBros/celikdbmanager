import assert from 'node:assert/strict';
import { test } from 'node:test';

import {
  buildBody,
  buildTestBody,
  buildUpdateBody,
  canClear,
  changed,
  check,
  initialSecrets,
  initialValues,
  isShown,
  keptSecrets,
  retypeStored,
  secretsMissing,
  secretsToRetype,
  summary,
  testNeedsRetype,
} from './form.ts';
import type { Connection, Field } from './wire.ts';

// A form shaped like the drivers' own (GET /drivers), with every kind and a
// condition; the screen must draw it without knowing what any field means.
const f = (p: Partial<Field> & Pick<Field, 'key' | 'kind'>): Field => ({
  label: `x.form.${p.key}`,
  help: '',
  required: false,
  default: '',
  choices: [],
  shown_when: null,
  ...p,
});

const FORM: Field[] = [
  f({ key: 'via', kind: 'choice', required: true, default: 'network', choices: [{ value: 'network', label: 'x.n' }, { value: 'socket', label: 'x.s' }] }),
  f({ key: 'host', kind: 'text', required: true, shown_when: { key: 'via', values: ['network'] } }),
  f({ key: 'socket', kind: 'path', required: true, default: '/run/db', shown_when: { key: 'via', values: ['socket'] } }),
  f({ key: 'port', kind: 'number', required: true, default: '5432' }),
  f({ key: 'compress', kind: 'toggle' }),
  f({ key: 'user', kind: 'text', required: true }),
  f({ key: 'password', kind: 'secret' }),
];

const stored: Connection = {
  id: 'c1',
  name: 'Lab',
  driver: 'x',
  values: { via: 'network', host: 'db.example', port: '5432', compress: 'false', user: 'ayşe' },
  secrets_set: ['password'],
  version: 7,
};

test('an untouched new form shows each field default, toggles as false', () => {
  assert.deepEqual(initialValues(FORM), { via: 'network', host: '', socket: '/run/db', port: '5432', compress: 'false', user: '' });
  assert.deepEqual(initialSecrets(FORM), { password: { mode: 'new', value: '' } });
});

test('an edited form starts from the stored values, and a stored secret is kept, never shown', () => {
  const values = initialValues(FORM, stored);
  assert.equal(values.host, 'db.example');
  assert.equal(values.user, 'ayşe');
  assert.deepEqual(initialSecrets(FORM, stored), { password: { mode: 'keep', value: '' } });
});

test('a field shows by its own condition on another field', () => {
  const host = FORM[1]!;
  const socket = FORM[2]!;
  assert.equal(isShown(host, { via: 'network' }, FORM), true);
  assert.equal(isShown(socket, { via: 'network' }, FORM), false);
  assert.equal(isShown(socket, { via: 'socket' }, FORM), true);
  // An untouched controller has its default.
  assert.equal(isShown(host, {}, FORM), true);
});

test('the check finds what the program would refuse, at the field', () => {
  const values = initialValues(FORM);
  const secrets = initialSecrets(FORM);
  assert.deepEqual(check(FORM, '', values, secrets), { name: 'form.problem.required', host: 'form.problem.required', user: 'form.problem.required' });
  const ok = { ...values, host: 'h', user: 'u' };
  assert.deepEqual(check(FORM, 'n', ok, secrets), {});
  assert.deepEqual(check(FORM, 'n', { ...ok, port: '54x' }, secrets), { port: 'form.problem.number' });
  assert.deepEqual(check(FORM, 'n', { ...ok, via: 'pipe' }, secrets), { via: 'form.problem.choice' });
  assert.deepEqual(check(FORM, 'n'.repeat(201), ok, secrets), { name: 'form.problem.name_long' });
  // A hidden required field is not asked for.
  assert.deepEqual(check(FORM, 'n', { ...ok, via: 'socket', host: '' }, secrets), {});
  // A required secret: given, kept, or missing.
  const req = FORM.map((x) => (x.kind === 'secret' ? { ...x, required: true } : x));
  assert.deepEqual(check(req, 'n', ok, { password: { mode: 'new', value: '' } }), { password: 'form.problem.required' });
  assert.deepEqual(check(req, 'n', ok, { password: { mode: 'keep', value: '' } }), {});
  assert.deepEqual(check(req, 'n', ok, { password: { mode: 'clear', value: '' } }), { password: 'form.problem.required' });
});

test('the body sends only shown fields, trims typed values, and a secret only when it changes', () => {
  const values = { via: 'network', host: ' h ', socket: '/run/db', port: '5432', compress: 'true', user: 'u' };
  assert.deepEqual(buildBody(FORM, 'x', ' Lab ', values, { password: { mode: 'new', value: ' p w ' } }), {
    name: 'Lab',
    driver: 'x',
    values: { via: 'network', host: 'h', port: '5432', compress: 'true', user: 'u' },
    secrets: { password: ' p w ' },
  });
  assert.deepEqual(buildBody(FORM, 'x', 'Lab', values, { password: { mode: 'keep', value: '' } }).secrets, {});
  assert.deepEqual(buildBody(FORM, 'x', 'Lab', values, { password: { mode: 'clear', value: '' } }).secrets, { password: '' });
  assert.deepEqual(buildBody(FORM, 'x', 'Lab', values, { password: { mode: 'replace', value: 'n' } }).secrets, { password: 'n' });
  assert.deepEqual(buildBody(FORM, 'x', 'Lab', values, { password: { mode: 'new', value: '' } }).secrets, {});
  const socket = buildBody(FORM, 'x', 'Lab', { ...values, via: 'socket' }, {});
  assert.deepEqual(socket.values, { via: 'socket', socket: '/run/db', port: '5432', compress: 'true', user: 'u' });
});

test('a test sends what the form holds; a kept secret must be typed again to test', () => {
  const values = initialValues(FORM, stored);
  const kept = initialSecrets(FORM, stored);
  assert.deepEqual(testNeedsRetype(FORM, values, kept), ['password']);
  assert.deepEqual(testNeedsRetype(FORM, values, { password: { mode: 'replace', value: 'p' } }), []);
  const body = buildTestBody(FORM, 'x', values, { password: { mode: 'clear', value: '' } });
  assert.deepEqual(body.secrets, {}, 'a cleared secret is not sent to a test as an empty password');
  assert.equal('name' in body, false);
});

test('a stored secret is kept only while the driver and every value stay the same', () => {
  const values = initialValues(FORM, stored);
  const kept = initialSecrets(FORM, stored);
  assert.deepEqual(secretsToRetype(FORM, stored, 'x', values, kept), [], 'unchanged');
  assert.deepEqual(secretsToRetype(FORM, undefined, 'x', values, kept), [], 'a new connection has nothing stored');
  assert.deepEqual(secretsToRetype(FORM, stored, 'x', { ...values, host: 'other.example' }, kept), ['password']);
  assert.deepEqual(secretsToRetype(FORM, stored, 'x', { ...values, via: 'socket' }, kept), ['password']);
  assert.deepEqual(secretsToRetype(FORM, stored, 'y', values, kept), ['password']);
  assert.deepEqual(secretsToRetype(FORM, stored, 'x', { ...values, host: 'other.example' }, { password: { mode: 'replace', value: 'p' } }), []);
  assert.deepEqual(secretsToRetype(FORM, stored, 'x', { ...values, host: 'other.example' }, { password: { mode: 'clear', value: '' } }), []);
  // The check says it at the field.
  assert.deepEqual(check(FORM, 'Lab', { ...values, host: 'other.example' }, kept, ['password']), { password: 'form.problem.retype' });
});

test('a stored secret of a field no longer shown is cleared, not asked for', () => {
  // A secret that shows only for one way of connecting, stored with it.
  const form = [...FORM, f({ key: 'host_key', kind: 'secret', shown_when: { key: 'via', values: ['network'] } })];
  const was: Connection = { ...stored, secrets_set: ['password', 'host_key'] };
  const values = { ...initialValues(form, was), via: 'socket' };
  const secrets = initialSecrets(form, was);
  const notKept = secretsToRetype(form, was, 'x', values, secrets);
  assert.deepEqual(notKept, ['password', 'host_key']);
  // The person is asked only for the one they can see…
  assert.deepEqual(check(form, 'Lab', values, secrets, notKept), { password: 'form.problem.retype' });
  // …and the hidden one goes as "", so the program clears it instead of refusing.
  const body = buildBody(form, 'x', 'Lab', values, { ...secrets, password: { mode: 'replace', value: 'p' } }, notKept);
  assert.deepEqual(body.secrets, { password: 'p', host_key: '' });
  // Without a change nothing is cleared.
  assert.deepEqual(buildBody(form, 'x', 'Lab', initialValues(form, was), secrets, []).secrets, {});
});

test('whether the form changed, and the one-line summary of a saved connection', () => {
  const start = { name: 'Lab', values: initialValues(FORM, stored), secrets: initialSecrets(FORM, stored) };
  assert.equal(changed(start, { ...start }), false);
  assert.equal(changed(start, { ...start, name: 'Lab 2' }), true);
  assert.equal(changed(start, { ...start, values: { ...start.values, port: '1' } }), true);
  assert.equal(changed(start, { ...start, secrets: { password: { mode: 'clear', value: '' } } }), true);
  assert.equal(summary(FORM, stored.values), 'db.example · 5432 · ayşe');
});

test('an edit names the version of the connection it was made from', () => {
  const body = { name: 'Lab', driver: 'x', values: {}, secrets: {} };
  assert.deepEqual(buildUpdateBody(body, stored), { ...body, version: 7 });
  assert.equal(buildUpdateBody(body, { version: 0 }).version, 0, 'version 0 is sent too');
});

// Since a509160 every driver's password field is required, and the program
// refuses a required secret that is missing or sent as "" (invalid_request,
// `the field "password" is required`), for a new connection, a test and an
// edit (internal/core/work/form.go, CheckConnection).
const REQUIRED = FORM.map((x) => (x.kind === 'secret' ? { ...x, required: true } : x));

test('a required secret is never offered for removal; one that is not required is', () => {
  assert.equal(canClear(REQUIRED.find((x) => x.key === 'password')!), false);
  assert.equal(canClear(FORM.find((x) => x.key === 'password')!), true);
  assert.equal(canClear(FORM.find((x) => x.key === 'host')!), false, 'only a secret is removed');
});

test('an edit of a connection saved without its required password asks for it from the start, a rename alone included', () => {
  const none: Connection = { ...stored, secrets_set: [] };
  const values = initialValues(REQUIRED, none);
  const secrets = initialSecrets(REQUIRED, none);
  assert.deepEqual(secretsMissing(REQUIRED, none, values), ['password']);
  assert.deepEqual(secretsMissing(REQUIRED, stored, values), [], 'a saved password is not missing');
  assert.deepEqual(secretsMissing(REQUIRED, undefined, values), [], 'a new connection is not an edit');
  assert.deepEqual(secretsMissing(FORM, none, values), [], 'a secret that is not required may be absent');
  // The rename alone is refused at the field before anything is sent, as the program would refuse it.
  assert.deepEqual(check(REQUIRED, 'Lab renamed', values, secrets), { password: 'form.problem.required' });
  assert.deepEqual(check(REQUIRED, 'Lab renamed', values, { password: { mode: 'new', value: 'p' } }), {});
  // Nothing is ever sent as "" for it: an empty field sends no secret.
  assert.deepEqual(buildBody(REQUIRED, 'x', 'Lab renamed', values, secrets).secrets, {});
  // A required secret hidden by its condition is not missing.
  const hidden = [...REQUIRED, f({ key: 'host_key', kind: 'secret', required: true, shown_when: { key: 'via', values: ['socket'] } })];
  assert.deepEqual(secretsMissing(hidden, none, values), ['password']);
});

test('a stored secret too long for this version: the edit keeps it, so the refusal is its, and the field asks for it again', () => {
  const kept = initialSecrets(REQUIRED, stored);
  assert.deepEqual(keptSecrets(REQUIRED, kept), ['password']);
  assert.deepEqual(keptSecrets(REQUIRED, { password: { mode: 'replace', value: 'p' } }), [], 'a typed one is sent, not kept');
  assert.deepEqual(keptSecrets(REQUIRED, initialSecrets(REQUIRED)), [], 'a new connection keeps nothing');
  const next = retypeStored(kept, 'password');
  assert.deepEqual(next, { password: { mode: 'replace', value: '' } });
  assert.deepEqual(check(REQUIRED, 'Lab', initialValues(REQUIRED, stored), next), { password: 'form.problem.required' }, 'until it is typed');
});
