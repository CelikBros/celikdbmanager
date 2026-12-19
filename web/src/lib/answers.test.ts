import assert from 'node:assert/strict';
import { test } from 'node:test';

import { ApiError, BODY_TOO_LARGE, DOOR_HOLD, DOOR_LEFT } from './api.ts';
import { BUSY_AFTER, nextRefusals, saysBusy, tooManyAnswers } from './busy.ts';
import { explain, needsPassword, statementError } from './explain.ts';
import { anySecretGiven, saveProblem, STORE_FALLBACK_BYTES, STORE_FALLBACK_SAVED, storeFull } from './form.ts';
import { MAX_PASSWORD_BYTES, refusedTooLong } from './password.ts';

// How the screens word the program's answers (internal/core/httpapi/wire.go)
// and the drivers' refusal of a sign-in the server did not check: which text
// each answer gets, what is read from its body, and when a list says that the
// program is busy; the bound a too-long answer carries (limit), and which bound
// a full store passed (bound, limit).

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

test('a too-long answer is said with the bound it carries: at the field it names, at a stored secret the edit keeps, or beside Save for the whole record', () => {
  const keys = ['host', 'user', 'password'];
  const invalid = (field: string | undefined, limit?: number) =>
    new ApiError(400, { code: 'invalid_request', message: 'the value is longer than 1024 bytes', ...(field === undefined ? {} : { field }), ...(limit === undefined ? {} : { limit }) } as never);
  // The program's own answers (internal/core/httpapi/wire.go, fail).
  assert.deepEqual(saveProblem(invalid('host', 1024), keys), { kind: 'field', field: 'host', limit: 1024 }, 'a value: 1024 bytes');
  assert.deepEqual(saveProblem(invalid('password', 4096), keys), { kind: 'field', field: 'password', limit: 4096 }, 'a typed secret: 4096 bytes');
  assert.deepEqual(saveProblem(invalid('name', 200), keys), { kind: 'field', field: 'name', limit: 200 }, 'the name: 200 characters');
  assert.deepEqual(saveProblem(invalid(undefined, 65536), keys), { kind: 'record', limit: 65536 }, 'the whole connection: 64 KiB');
  // A stored secret the edit keeps (nothing sent for it) that an older version saved past today's bound.
  assert.deepEqual(saveProblem(invalid('password', 4096), keys, ['password']), { kind: 'stored_secret', field: 'password', limit: 4096 });
  assert.deepEqual(saveProblem(invalid('host', 1024), keys, ['password']), { kind: 'field', field: 'host', limit: 1024 }, 'a value is still a value');
  // No other invalid_request carries a limit: without one it is not about a length.
  assert.equal(saveProblem(invalid('password'), keys), null, 'the required password the form missed is explained below the form');
  assert.equal(saveProblem(invalid(undefined), keys), null, 'more values than a connection holds is not "too long"');
  assert.equal(saveProblem(invalid('unknown_field', 1024), keys), null, 'a field the form does not have is explained below the form');
  assert.equal(saveProblem(new ApiError(409, { code: 'edited_elsewhere', message: '' }), keys), null);
  assert.equal(saveProblem(new ApiError(422, { code: 'secret_required', message: '', field: 'password', limit: 4096 } as never), keys), null, 'only invalid_request is a length');
  assert.equal(saveProblem(new Error('x'), keys), null);
});

test('store_full says its bound and number, read from the answer; the fallbacks only where the answer says none', () => {
  const full = (body: object) => new ApiError(409, { code: 'store_full', message: '', ...body } as never);
  const count = saveProblem(full({ bound: 'count', limit: 200 }), []);
  assert.deepEqual(count, { kind: 'store_full', bound: 'count', limit: 200 });
  const size = saveProblem(full({ bound: 'size', limit: 16777216 }), []);
  assert.deepEqual(size, { kind: 'store_full', bound: 'size', limit: 16777216 });
  assert.deepEqual(saveProblem(full({}), []), { kind: 'store_full', bound: null, limit: null }, 'an older answer says neither');
  assert.deepEqual(saveProblem(full({ bound: 'colour', limit: 3 }), []), { kind: 'store_full', bound: null, limit: null }, 'a bound this page does not know says nothing');
  assert.equal(new ApiError(409, { code: 'store_full', message: '', bound: 7 } as never).bound, '');

  assert.ok(count?.kind === 'store_full' && size?.kind === 'store_full');
  assert.deepEqual(storeFull(count, true), { which: 'count', count: 200, mib: 16 });
  assert.deepEqual(storeFull(size, false), { which: 'size', count: STORE_FALLBACK_SAVED, mib: 16 });
  assert.deepEqual(storeFull({ kind: 'store_full', bound: 'count', limit: 150 }, true).count, 150, 'the number is the answer’s, not the page’s');
  assert.equal(storeFull({ kind: 'store_full', bound: 'size', limit: 12 << 20 }, true).mib, 12);
  assert.equal(storeFull({ kind: 'store_full', bound: 'size', limit: 12.5 * (1 << 20) }, true).mib, 12.5, 'a bound not in whole MiB keeps one decimal');
  assert.deepEqual(storeFull({ kind: 'store_full', bound: null, limit: null }, true), { which: 'either', count: STORE_FALLBACK_SAVED, mib: STORE_FALLBACK_BYTES / (1 << 20) }, 'a new connection, not said: both bounds');
  assert.equal(storeFull({ kind: 'store_full', bound: null, limit: null }, false).which, 'size', 'an edit, not said: only the size refuses an edit');
});

test('the administrator password refused as too long is said at its field with the program’s bound', () => {
  const long = (limit?: number) => new ApiError(422, { code: 'password_too_long', message: 'the password must be at most 1024 bytes long', field: 'password', ...(limit === undefined ? {} : { limit }) } as never);
  assert.equal(refusedTooLong(long(1024)), 1024);
  assert.equal(refusedTooLong(long(512)), 512, 'the number is the answer’s');
  assert.equal(refusedTooLong(long()), MAX_PASSWORD_BYTES, 'without one, the page’s own');
  assert.equal(refusedTooLong(new ApiError(401, { code: 'wrong_password', message: '' })), null);
  assert.equal(refusedTooLong(new Error('password_too_long')), null);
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

test('locked (409) is the tool’s family, but its words are the database’s: the engine’s message, said with the database’s lead-in', () => {
  const err = new ApiError(409, { code: 'locked', message: 'canceling statement due to lock timeout', state: '55P03' });
  const e = explain(err);
  assert.equal(e.title, 'err.tool.locked.title');
  assert.equal(e.words, 'canceling statement due to lock timeout');
  assert.equal(e.wordsFrom, 'database');
  assert.equal(explain(new ApiError(409, { code: 'not_now', message: 'a statement of this console is running' })).wordsFrom, 'program', 'not_now keeps the program’s lead-in');
});

test('the panel way\'s answers: what holds a busy sign-in chooses the fix; the rights words are shown; the others have their own texts', () => {
  const busy = (details?: string[]) => explain(new ApiError(409, { code: 'connection_busy', message: 'm', details }));
  assert.equal(busy(['console_transaction']).next, 'err.tool.connection_busy.next_console_transaction');
  assert.equal(busy(['request', 'console']).next, 'err.tool.connection_busy.next_console', 'a console comes before a request');
  assert.equal(busy(['console_transaction', 'console']).next, 'err.tool.connection_busy.next_console_transaction');
  assert.equal(busy(['request']).next, 'err.tool.connection_busy.next_request');
  assert.equal(busy().next, 'err.tool.connection_busy.next');
  assert.equal(busy(['other_word']).next, 'err.tool.connection_busy.next');
  assert.equal(busy().title, 'err.tool.connection_busy.title');

  const limit = explain(new ApiError(503, { code: 'connection_limit', message: 'm' }));
  assert.equal(limit.title, 'err.tool.connection_limit.title');
  assert.equal(limit.who, 'nobody');

  const priv = explain(new ApiError(422, { code: 'privileged_user', message: 'm', details: ['superuser', 'create_role'] }));
  assert.equal(priv.title, 'err.engine.privileged_user.title');
  assert.deepEqual(priv.rights, ['superuser', 'create_role']);
  assert.equal(priv.wordsFrom, 'program', 'the driver’s refusal, not the database’s words');
  assert.deepEqual(busy(['console']).rights, [], 'only privileged_user shows rights');

  for (const status of [403, 404, 409, 422]) {
    const nl = explain(new ApiError(status, { code: 'database_not_listed', message: 'm' }));
    assert.equal(nl.title, 'err.tool.database_not_listed.title', String(status));
  }
  const many = explain(new ApiError(429, { code: 'too_many_answers', message: 'm' }));
  assert.equal(many.title, 'err.tool.too_many_answers.title');
  for (const code of [DOOR_HOLD, DOOR_LEFT]) {
    const d = explain(new ApiError(503, { code, message: 'the door\'s words' }));
    // A hold that carries no word of whether it was passed on is one that did not say: the general title.
    assert.equal(d.title, code === DOOR_HOLD ? 'err.tool.door_hold.unsaid.title' : `err.tool.${code}.title`);
    assert.equal(d.words, '', 'the door\'s words are never shown');
  }
});

test('a body over 1 MiB the page did not send: its own title and fix, the person’s to change, nothing of the program’s words', () => {
  const big = explain(new ApiError(413, { code: BODY_TOO_LARGE, message: '' }));
  assert.equal(big.title, 'err.tool.body_too_large.title');
  assert.equal(big.next, 'err.tool.body_too_large.next');
  assert.equal(big.who, 'you');
  assert.equal(big.words, '');
  assert.equal(big.doorWords, null);
});

test('a passing answer of the door: its own sentence is carried apart from the program’s words', () => {
  const words = { en: 'Wait a moment.', tr: 'Biraz bekleyin.' };
  const held = explain(new ApiError(503, { code: DOOR_HOLD, message: '' }, { doorWords: words }));
  assert.deepEqual(held.doorWords, words);
  assert.equal(held.words, '');
  assert.equal(explain(new ApiError(503, { code: DOOR_HOLD, message: '' })).doorWords, null);
});

test('a statement run as a read that the server refused for writing has its own title and next step; any other refused statement keeps the usual ones', () => {
  const body = { code: 'statement_rejected', message: 'nothing was changed: the statement reads as a read, and the console ran it in a read-only transaction', state: '25006', position: -1 };
  const wrote = explain(statementError({ ...body, details: ['read_wrote'] }));
  assert.equal(wrote.title, 'err.engine.statement_rejected.read_wrote.title');
  assert.equal(wrote.next, 'err.engine.statement_rejected.read_wrote.next');
  assert.equal(wrote.who, 'you');
  assert.equal(wrote.words, body.message, 'the words stay under the technical details');
  assert.equal(wrote.wordsFrom, 'program', 'the driver’s sentence, the server’s words inside it');
  assert.equal(wrote.code, 'statement_rejected');
  assert.equal(wrote.state, '25006');
  const other = explain(statementError(body));
  assert.equal(other.title, 'err.engine.statement_rejected.title');
  assert.equal(other.next, 'err.engine.statement_rejected.next');
  assert.equal(other.wordsFrom, 'database');
  // The detail word alone decides, and only on that code.
  assert.equal(explain(statementError({ ...body, details: ['console'] })).title, 'err.engine.statement_rejected.title');
  assert.equal(explain(statementError({ ...body, code: 'engine_error', details: ['read_wrote'] })).title, 'err.engine.engine_error.title');
  assert.equal(explain(new ApiError(409, { ...body, details: ['read_wrote'] })).title, 'err.tool.unknown.title', 'not an engine’s answer');
});

test('a statement that could not be stopped (not_stopped): its own title and fix, the engine’s limit and not the person’s, with the database’s words beside it; never said as stopped', async () => {
  const { changeProblem } = await import('./change.ts');
  const { tableProblem } = await import('./tableFlow.ts');
  const { translate } = await import('../i18n/i18n.ts');
  const body = { code: 'not_stopped', message: 'the statement could not be stopped and ran to its end', state: '', position: -1 };
  // As the whole request's answer (a change's run, a structure run, a run of the console) and as one statement's.
  for (const err of [new ApiError(422, body), statementError(body)]) {
    const e = explain(err);
    assert.equal(e.title, 'err.engine.not_stopped.title');
    assert.equal(e.next, 'err.engine.not_stopped.next');
    assert.equal(e.who, 'nobody', 'the engine’s limit, not the person’s doing');
    assert.equal(e.words, body.message, 'the engine’s words beside it');
    assert.equal(e.wordsFrom, 'database');
    assert.equal(e.code, 'not_stopped');
  }
  for (const lang of ['en', 'tr'] as const) {
    const title = translate(lang, 'err.engine.not_stopped.title');
    const next = translate(lang, 'err.engine.not_stopped.next');
    assert.notEqual(title, translate(lang, 'err.engine.stopped.title'), `${lang}: not said as stopped`);
    assert.match(title, lang === 'en' ? /may have finished/ : /bitmiş olabilir/, `${lang}: it may have finished`);
    assert.match(next, lang === 'en' ? /Read the rows or the structure again/ : /satırları ya da yapıyı yeniden okuyun/, `${lang}: read again before trying again`);
    assert.doesNotMatch(`${title} ${next}`, lang === 'en' ? /[Nn]othing (was )?(changed|done)/ : /hiçbir şey (değişmedi|yapılmadı)/, `${lang}: never said as a failure with nothing done`);
  }
  // A change's run and a structure run explain it as every failure is (its own title and fix), never as their stop.
  const err = new ApiError(422, body);
  assert.equal(changeProblem(err, 'run').fix, 'general');
  assert.equal(tableProblem(err, 'run').fix, 'general', 'not the time limit’s “what the plan said”');
});

test('a request sent with no answer is said as unknown: it may or may not have run, or have been done; never failed, never done', async () => {
  const { translate } = await import('../i18n/i18n.ts');
  const { NO_ANSWER } = await import('./api.ts');
  for (const u of ['run', 'done'] as const) {
    const e = explain(new ApiError(0, { code: NO_ANSWER, message: '' }, { unanswered: u }));
    assert.equal(e.title, `err.tool.no_answer.${u}.title`);
    assert.equal(e.next, `err.tool.no_answer.${u}.next`);
    assert.equal(e.tone, 'unknown');
    assert.equal(e.who, 'nobody');
    for (const lang of ['en', 'tr'] as const) {
      const title = translate(lang, e.title);
      assert.match(title, lang === 'en' ? /may or may not have/ : /da olabilir, .* da\./, `${lang} ${u}`);
      assert.doesNotMatch(title, lang === 'en' ? /fail|was done|ran\b/ : /başarısız|yapıldı\b|çalıştı\b/, `${lang} ${u}: never failed, never done`);
    }
  }
  for (const e of [explain(new ApiError(0, { code: NO_ANSWER, message: '' })), explain(new ApiError(0, { code: NO_ANSWER, message: '' }, { unanswered: 'nothing' }))]) {
    assert.equal(e.title, 'err.tool.no_answer.title', 'a read: as before');
    assert.equal(e.tone, 'failed');
  }
  assert.equal(explain(new ApiError(422, { code: 'engine_error', message: 'x' })).tone, 'failed');
});

test('a request the panel\'s door held after it passed it on, or without saying that it did not, is said as unknown, with the door\'s sentence beside it; never "try again"', async () => {
  const { translate } = await import('../i18n/i18n.ts');
  const words = { en: 'The door says so.', tr: 'Kapı böyle diyor.' };
  for (const u of ['run', 'done'] as const) {
    const e = explain(new ApiError(503, { code: DOOR_HOLD, message: '' }, { unanswered: u, doorWords: words, doorSent: 'yes' }));
    // A door that did not say whether it passed it on: the same words, and its sentence nowhere.
    const unsaid = explain(new ApiError(503, { code: DOOR_HOLD, message: '' }, { unanswered: u, doorWords: words, doorSent: 'unsaid' }));
    assert.deepEqual({ ...unsaid, doorAside: words }, e, `${u}: unsaid is said as yes, but for the door's sentence`);
    assert.equal(unsaid.doorAside, null, `${u}: unsaid, the door's sentence is not beside it`);
    assert.equal(unsaid.doorWords, null, `${u}: nor in its place`);
    assert.equal(e.title, `err.tool.door_hold.${u}.title`);
    assert.equal(e.next, `err.tool.door_hold.${u}.next`);
    assert.equal(e.tone, 'unknown');
    assert.equal(e.who, 'nobody');
    assert.equal(e.doorWords, null, 'the door\'s sentence does not take the page\'s place');
    assert.deepEqual(e.doorAside, words, 'it is said beside it');
    for (const lang of ['en', 'tr'] as const) {
      const title = translate(lang, e.title);
      const next = translate(lang, e.next);
      assert.match(title, lang === 'en' ? /panel answered that it cannot pass requests on right now, and it is not known whether this one reached the program and (ran|was done)/ : /Panel şu anda istekleri iletemediğini bildirdi; bu isteğin programa ulaşıp .* bilinmiyor/, `${lang} ${u}`);
      assert.doesNotMatch(`${title} ${next}`, lang === 'en' ? /try again|[Nn]othing (was )?(changed|done|closed)/ : /yeniden deneyin|[Hh]içbir şey/, `${lang} ${u}: never "try again", never "nothing done"`);
      assert.match(next, lang === 'en' ? /before you (run|do) it again/ : /yeniden (çalıştırmadan|yapmadan) önce/, `${lang} ${u}: look before repeating`);
    }
  }
  // Not passed on (the door said 0), or a request that changes nothing: a hold
  // as before, the door's sentence in place after 0 and when the door did not
  // say; after 1 the page's own words alone (that sentence speaks of a request
  // that may have been done), and they say the panel could not bring the
  // answer back, not that it cannot pass this on. After a door that did not
  // say, the page's own title (said when the door gives no sentence in the
  // page's language) is the general one: a door of an earlier build may have
  // passed it on.
  for (const [extra, inPlace, title] of [
    [{ unanswered: 'nothing' as const, doorWords: words, doorSent: 'no' as const }, true, 'err.tool.door_hold.title'],
    [{ unanswered: 'nothing' as const, doorWords: words, doorSent: 'unsaid' as const }, true, 'err.tool.door_hold.unsaid.title'],
    [{ unanswered: 'nothing' as const, doorSent: 'unsaid' as const }, true, 'err.tool.door_hold.unsaid.title'],
    [{ doorWords: words }, true, 'err.tool.door_hold.unsaid.title'],
    [{ unanswered: 'nothing' as const, doorWords: words, doorSent: 'yes' as const }, false, 'err.tool.door_hold.passed.title'],
    [{ doorWords: words, doorSent: 'yes' as const }, false, 'err.tool.door_hold.passed.title'],
  ] as const) {
    const e = explain(new ApiError(503, { code: DOOR_HOLD, message: '' }, extra));
    assert.equal(e.title, title, JSON.stringify(extra));
    assert.equal(e.next, inPlace ? 'err.tool.door_hold.next' : 'err.tool.door_hold.passed.next', JSON.stringify(extra));
    assert.deepEqual(e.doorWords, inPlace && 'doorWords' in extra ? words : null, JSON.stringify(extra));
    assert.equal(e.doorAside, null);
    assert.equal(e.tone, 'failed');
  }
  const passed = explain(new ApiError(429, { code: DOOR_HOLD, message: '' }, { unanswered: 'nothing', doorSent: 'yes' }));
  assert.equal(translate('en', passed.title), 'The panel could not bring the answer back right now.');
  assert.equal(translate('en', passed.next), 'Wait a moment, then try again.');
  assert.equal(translate('tr', passed.title), 'Panel şu anda yanıtı geri getiremedi.');
  assert.equal(translate('tr', passed.next), 'Biraz bekleyin, sonra yeniden deneyin.');
  const unsaid = explain(new ApiError(503, { code: DOOR_HOLD, message: '' }, { unanswered: 'nothing', doorSent: 'unsaid' }));
  assert.equal(translate('en', unsaid.title), 'The panel cannot pass requests on right now.');
  assert.equal(translate('en', unsaid.next), 'Wait a moment, then try again.');
  assert.equal(translate('tr', unsaid.title), 'Panel şu anda istekleri iletemiyor.');
  assert.equal(translate('tr', unsaid.next), 'Biraz bekleyin, sonra yeniden deneyin.');
  // After 'no' the words stay "cannot pass this on".
  const no = explain(new ApiError(503, { code: DOOR_HOLD, message: '' }, { unanswered: 'nothing', doorSent: 'no' }));
  assert.equal(translate('en', no.title), 'The panel cannot pass this on right now.');
  assert.equal(explain(new ApiError(0, { code: 'no_answer', message: '' }, { unanswered: 'run' })).doorAside, null);
});

test('a request the page did not send while it gets no answer says so, and that nothing was done', async () => {
  const { translate } = await import('../i18n/i18n.ts');
  const { NOT_SENT } = await import('./api.ts');
  const e = explain(new ApiError(0, { code: NOT_SENT, message: '' }));
  assert.equal(e.title, 'err.tool.not_sent.title');
  assert.equal(e.next, 'err.tool.not_sent.next');
  assert.equal(e.tone, 'blocked');
  assert.equal(e.words, '');
  assert.match(translate('en', 'err.tool.not_sent.title'), /Nothing was done/);
  assert.match(translate('tr', 'err.tool.not_sent.title'), /Hiçbir şey yapılmadı/);
});

test('the page\'s own close_unknown is said with its own words, blocked, and never as the program\'s', async () => {
  const { closeUnknownError } = await import('./guard.ts');
  const e = explain(closeUnknownError());
  assert.equal(e.title, 'err.tool.close_unknown.title');
  assert.equal(e.next, 'err.tool.close_unknown.next');
  assert.equal(e.tone, 'blocked');
  assert.equal(e.words, '', 'no words of the program');
});

test('an open whose outcome is not known has its own words; the same answers elsewhere keep theirs', async () => {
  const { NO_ANSWER } = await import('./api.ts');
  const noAnswer = new ApiError(0, { code: NO_ANSWER, message: '' }, { unanswered: 'done' });
  const held = new ApiError(503, { code: DOOR_HOLD, message: '' }, { unanswered: 'done' });
  assert.equal(explain(noAnswer, { open: true }).title, 'err.tool.no_answer.open.title');
  assert.equal(explain(noAnswer, { open: true }).next, 'err.tool.no_answer.open.next');
  assert.equal(explain(held, { open: true }).title, 'err.tool.door_hold.open.title');
  assert.equal(explain(noAnswer).title, 'err.tool.no_answer.done.title', 'not an open: as before');
  assert.equal(explain(held).title, 'err.tool.door_hold.done.title');
  // A hold that did not pass the open on, and an answered refusal: as before, with or without the context.
  const notPassed = new ApiError(503, { code: DOOR_HOLD, message: '' });
  assert.equal(explain(notPassed, { open: true }).title, explain(notPassed).title);
  const refused = new ApiError(422, { code: 'sign_in_refused', message: '' });
  assert.equal(explain(refused, { open: true }).title, explain(refused).title);
});

test('a busy refusal marked as a session this page cannot see has its own next step', async () => {
  const { StatementWatch } = await import('./statementWait.ts');
  const { Client } = await import('./api.ts');
  const w = new StatementWatch();
  w.madeUnseen();
  const inner = Object.create(Client.prototype) as InstanceType<typeof Client>;
  inner.request = async () => {
    throw new ApiError(409, { code: 'connection_busy', message: 'm', details: ['console'] });
  };
  const err = await w.client(inner, 'c1').post('/api/v1/connections/c1/list', { path: [] }).catch((x: unknown) => x);
  assert.equal(explain(err).next, 'err.tool.connection_busy.next_unseen');
  assert.equal(explain(err).title, 'err.tool.connection_busy.title', 'the same refusal, said as such');
  assert.equal(explain(new ApiError(409, { code: 'connection_busy', message: 'm', details: ['console'] })).next, 'err.tool.connection_busy.next_console', 'unmarked: as before');
});
