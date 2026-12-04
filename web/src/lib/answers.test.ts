import assert from 'node:assert/strict';
import { test } from 'node:test';

import { ApiError } from './api.ts';
import { BUSY_AFTER, nextRefusals, saysBusy, tooManyAnswers } from './busy.ts';
import { explain, needsPassword } from './explain.ts';
import { anySecretGiven, saveProblem, STORE_MAX_SAVED, storeFullCase } from './form.ts';

// How the screens word the program's answers since its seventh fix round
// (internal/core, 9adcc9f) and the drivers' refusal of a sign-in the server
// did not check: which text each answer gets, what is read from its body, and
// when a list says that the program is busy.

const busy = () => new ApiError(429, { code: 'too_many_answers', message: 'busy' });

test('too_many_answers is told apart from the other 429s and from other codes', () => {
  assert.equal(tooManyAnswers(busy()), true);
  assert.equal(tooManyAnswers(new ApiError(429, { code: 'too_many_requests', message: '' })), false);
  assert.equal(tooManyAnswers(new ApiError(409, { code: 'too_many_answers', message: '' })), false);
  assert.equal(tooManyAnswers(new Error('too_many_answers')), false);
});

test('a list says it is busy after three refusals in a row, and any answer or other error starts the count again', () => {
  assert.equal(BUSY_AFTER, 3);
  let n = 0;
  n = nextRefusals(n, busy());
  n = nextRefusals(n, busy());
  assert.equal(saysBusy(n), false, 'two refusals say nothing');
  n = nextRefusals(n, busy());
  assert.equal(saysBusy(n), true, 'the third does');
  assert.equal(nextRefusals(n, new ApiError(500, { code: 'internal_error', message: '' })), 0, 'another error starts again');
  assert.equal(nextRefusals(n, null), 0, 'an answer starts again');
  n = nextRefusals(0, busy());
  n = nextRefusals(n, new ApiError(503, { code: 'request_timeout', message: '' }));
  n = nextRefusals(n, busy());
  n = nextRefusals(n, busy());
  assert.equal(saysBusy(n), false, 'only refusals in a row count');
});

test('the refusals get their own texts, with the program’s fixed message left out', () => {
  const e = explain(busy());
  assert.equal(e.title, 'err.tool.too_many_answers.title');
  assert.equal(e.next, 'err.tool.too_many_answers.next');
  assert.equal(e.words, '');
  const full = explain(new ApiError(409, { code: 'store_full', message: 'the store holds as many connections as it may' }));
  assert.equal(full.title, 'err.tool.store_full.title');
  assert.equal(full.words, '');
  const notNow = explain(new ApiError(409, { code: 'not_now', message: 'the search path is too long' }));
  assert.equal(notNow.title, 'err.tool.not_now.title');
  assert.equal(notNow.words, 'the search path is too long', 'the reason is the database’s own words beside the text');
});

test('the optional limit is read from the error body only when it is a positive whole number', () => {
  const at = (limit: unknown) => new ApiError(400, { code: 'invalid_request', message: '', field: 'host', limit } as never).limit;
  assert.equal(at(1024), 1024);
  assert.equal(at(undefined), null);
  assert.equal(at('1024'), null);
  assert.equal(at(0), null);
  assert.equal(at(-1), null);
  assert.equal(at(10.5), null);
  assert.equal(at(Number.MAX_SAFE_INTEGER + 2), null);
});

test('a refused save is said at the field the answer names, beside Save for the whole record, or as a full store', () => {
  const keys = ['host', 'user', 'password'];
  const invalid = (field: string | undefined, limit?: number) =>
    new ApiError(400, { code: 'invalid_request', message: 'the value is longer than 1024 bytes', ...(field === undefined ? {} : { field }), ...(limit === undefined ? {} : { limit }) } as never);
  assert.deepEqual(saveProblem(invalid('host', 1024), keys), { kind: 'field', field: 'host', limit: 1024 });
  assert.deepEqual(saveProblem(invalid('password'), keys), { kind: 'field', field: 'password', limit: null }, 'without a limit, none is said');
  assert.deepEqual(saveProblem(invalid('name', 1024), keys), { kind: 'field', field: 'name', limit: 1024 });
  assert.deepEqual(saveProblem(invalid(undefined, 65536), keys), { kind: 'record', limit: 65536 });
  assert.deepEqual(saveProblem(invalid(undefined), keys), { kind: 'record', limit: null });
  assert.equal(saveProblem(invalid('unknown_field'), keys), null, 'a field the form does not have is explained below the form');
  assert.deepEqual(saveProblem(new ApiError(409, { code: 'store_full', message: '' }), keys), { kind: 'store_full' });
  assert.equal(saveProblem(new ApiError(409, { code: 'edited_elsewhere', message: '' }), keys), null);
  assert.equal(saveProblem(new Error('x'), keys), null);
});

test('a full store is worded by the bound it passed: the count only for a new connection', () => {
  assert.equal(storeFullCase(STORE_MAX_SAVED, true), 'count');
  assert.equal(storeFullCase(STORE_MAX_SAVED - 1, true), 'size');
  assert.equal(storeFullCase(null, true), null, 'not counted: both bounds are said');
  assert.equal(storeFullCase(STORE_MAX_SAVED, false), 'size', 'an edit passes only the size');
  assert.equal(storeFullCase(null, false), 'size');
});

test('no_password_check is the administrator’s; with no password at all it says only that one is needed', () => {
  const err = new ApiError(422, { code: 'no_password_check', message: 'the server let the sign-in through without checking the password' });
  const checked = explain(err);
  assert.equal(checked.title, 'err.engine.no_password_check.title');
  assert.equal(checked.next, 'err.engine.no_password_check.next');
  assert.equal(checked.who, 'dbadmin');
  assert.equal(checked.wordsFrom, 'program', 'the words are the driver’s, not the database’s');
  assert.equal(explain(err, { passwordGiven: true }).title, 'err.engine.no_password_check.title');
  const none = explain(err, { passwordGiven: false });
  assert.equal(none.title, 'err.engine.no_password_check.none.title');
  assert.equal(none.next, 'err.engine.no_password_check.none.next');
  assert.equal(none.who, 'you');
  assert.equal(none.code, 'no_password_check', 'the details keep the code');
  assert.equal(explain(new ApiError(422, { code: 'sign_in_refused', message: '' }), { passwordGiven: false }).title, 'err.engine.sign_in_refused.title', 'other codes are not changed');
  assert.equal(needsPassword(err, false), true, 'an edit is offered to give the password');
  assert.equal(needsPassword(err, true), false, 'with a password, an edit does not help');
  assert.equal(needsPassword(new ApiError(422, { code: 'sign_in_refused', message: '' }), false), false);
});

test('a form gives a password when one is typed, or a stored one stays', () => {
  assert.equal(anySecretGiven({}), false);
  assert.equal(anySecretGiven({ password: { mode: 'new', value: '' } }), false);
  assert.equal(anySecretGiven({ password: { mode: 'new', value: 'x' } }), true);
  assert.equal(anySecretGiven({ password: { mode: 'keep', value: '' } }), true);
  assert.equal(anySecretGiven({ password: { mode: 'clear', value: '' } }), false);
  assert.equal(anySecretGiven({ password: { mode: 'replace', value: '' } }), false);
});
