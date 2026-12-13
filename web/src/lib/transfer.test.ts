import assert from 'node:assert/strict';
import { test } from 'node:test';

import { en } from '../i18n/en.ts';
import { tr } from '../i18n/tr.ts';
import {
  canCancel,
  canDownload,
  canRemove,
  canRun,
  canStop,
  CONTENTS,
  ended,
  exportBody,
  FAILURE_CODES,
  failureCode,
  formsOf,
  importBody,
  jobPath,
  keepsWhatRan,
  listTables,
  notStopped,
  optionsOf,
  arriving,
  fileNameOf,
  nothingRanNote,
  openedOf,
  removedAt,
  ROUTE_CODES,
  routeCode,
  runToSend,
  safeFileName,
  saidOf,
  sendBlocked,
  afterStoppedSending,
  confirmSays,
  shownFields,
  startValues,
  stillOpened,
  stopAsks,
  stopMetArriving,
  tableLabel,
  tooLarge,
  transferActs,
  treeAfter,
  working,
  type ImportPlan,
  type Job,
  type JobState,
  type Said,
  type TransferForms,
} from './transfer.ts';
import type { Feature, Field } from './wire.ts';

const plan = (atomic: boolean): ImportPlan => ({
  program: 'client',
  args: ['--x'],
  env: [],
  database: ['db'],
  user: 'u',
  atomic,
  note: 'drv.transfer.note',
  code: '',
  unknown: false,
});

function job(over: Partial<Job> = {}): Job {
  return {
    id: '0123456789abcdef0123456789abcdef',
    kind: 'import',
    connection: 'c1',
    path: ['db'],
    state: 'ready',
    created: '2026-12-13T10:00:00Z',
    started: '',
    ended: '',
    expires: '',
    progress: { bytes: 0, total: 0 },
    tables: [],
    content: '',
    compress: false,
    options: {},
    file: { name: 'import-0123456789ab', size: 10, sha256: 'ab', compressed: false },
    log: [],
    log_cut: 0,
    error: null,
    inspection: { statements: 2, kinds: [{ words: 'CREATE TABLE', count: 1 }], kinds_cut: false, rows: 0, destructive: 0, code: 0, refusals: [], refusals_cut: false, blank: [] },
    plan: plan(true),
    confirmation: 'conf-1',
    ...over,
  };
}

const supported = (id: string): Feature => ({ id, support: 'supported' }) as Feature;

test('Export and Import are offered on a database alone, each only with its feature', () => {
  const both = [supported('transfer.export'), supported('transfer.import')];
  assert.deepEqual(transferActs(both, ['db']), ['export', 'import']);
  assert.deepEqual(transferActs([supported('transfer.export')], ['db']), ['export']);
  assert.deepEqual(transferActs([supported('transfer.import')], ['db']), ['import']);
  assert.deepEqual(transferActs([], ['db']), []);
  assert.deepEqual(transferActs([{ id: 'transfer.export', support: 'not_supported' } as Feature], ['db']), [], 'a feature said not supported offers nothing');
  assert.deepEqual(transferActs(null, ['db']), []);
  assert.deepEqual(transferActs(both, []), [], 'not on the connection');
  assert.deepEqual(transferActs(both, ['db', 'public']), [], 'not on a schema');
});

test('a driver\'s forms are found by its identifier', () => {
  const forms: TransferForms = {
    offered: true,
    limits: { max_file_bytes: 1, max_expanded_bytes: 1, export_seconds: 1, inspect_seconds: 1, import_seconds: 1, keep_seconds: 1, max_jobs: 8, max_working: 2, max_disk_bytes: 1 },
    drivers: [{ driver: 'a', export: [], import: [] }],
  };
  assert.equal(formsOf(forms, 'a')?.driver, 'a');
  assert.equal(formsOf(forms, 'b'), null);
  assert.equal(formsOf(null, 'a'), null);
  assert.equal(formsOf(forms, null), null);
});

test('a job\'s state says what may be done: a run only from ready with its plan, its confirmation and no refusal', () => {
  assert.ok(canRun(job()));
  assert.ok(!canRun(job({ state: 'inspecting' })));
  assert.ok(!canRun(job({ state: 'refused' })));
  assert.ok(!canRun(job({ state: 'running' })));
  assert.ok(!canRun(job({ plan: null })));
  assert.ok(!canRun(job({ confirmation: '' })));
  assert.ok(!canRun(job({ kind: 'export' })));
  const refused = job().inspection!;
  assert.ok(!canRun(job({ inspection: { ...refused, refusals: [{ line: 3, rule: 'r', reason: 'k', excerpt: 'x' }] } })), 'a refusal keeps the file from running');

  const states: JobState[] = ['awaiting_file', 'inspecting', 'ready', 'refused', 'running', 'done', 'failed', 'cancelled'];
  for (const s of states) {
    const j = job({ state: s });
    assert.equal(working(j), s === 'running' || s === 'inspecting', s);
    assert.equal(canStop(j), s === 'running' || s === 'inspecting', s);
    assert.equal(canRemove(j), !(s === 'running' || s === 'inspecting'), s);
    assert.equal(canCancel(j), s === 'awaiting_file' || s === 'ready', s);
    assert.equal(ended(j), s === 'done' || s === 'failed' || s === 'cancelled' || s === 'refused', s);
  }
  assert.ok(canDownload(job({ kind: 'export', state: 'done' })));
  assert.ok(!canDownload(job({ kind: 'export', state: 'done', file: null })));
  assert.ok(!canDownload(job({ kind: 'export', state: 'running' })));
  assert.ok(!canDownload(job({ kind: 'import', state: 'done' })));
});

test('a job\'s time of removal is said only where it holds: never while it works, when its time is set again at its end', () => {
  const at = '2026-12-13T11:00:00Z';
  assert.equal(removedAt(job({ state: 'running', expires: at })), '');
  assert.equal(removedAt(job({ state: 'inspecting', expires: at })), '');
  for (const s of ['awaiting_file', 'ready', 'refused', 'done', 'failed', 'cancelled'] as const) assert.equal(removedAt(job({ state: s, expires: at })), at, s);
  assert.equal(removedAt(job({ state: 'done', expires: '' })), '');
});

test('a stop whose end could not be confirmed is said as its own end, never as cancelled or done', () => {
  const failure = { code: 'not_stopped', message: '', state: '', fix: '', program: '', found: '', least: '', details: [] };
  const j = job({ state: 'failed', error: failure });
  assert.ok(notStopped(j));
  assert.equal(saidOf(j), 'not_stopped');
  assert.equal(saidOf(job({ state: 'failed', error: { ...failure, code: 'client_failed' } })), 'failed');
  assert.equal(saidOf(job({ state: 'cancelled' })), 'cancelled');
  assert.equal(saidOf(job({ state: 'done' })), 'done');
  assert.ok(!notStopped(job({ state: 'cancelled', error: failure })), 'only a failed job carries it');
});

test('Stop asks first only where what ran is kept', () => {
  assert.ok(keepsWhatRan(job({ plan: plan(false) })));
  assert.ok(!keepsWhatRan(job({ plan: plan(true) })));
  assert.ok(keepsWhatRan(job({ plan: null })), 'without a plan nothing is known: the page says what keeps more');
  assert.ok(!keepsWhatRan(job({ kind: 'export', plan: null })));
  assert.ok(stopAsks(job({ state: 'running', plan: plan(false) })));
  assert.ok(!stopAsks(job({ state: 'running', plan: plan(true) })));
  assert.ok(!stopAsks(job({ state: 'inspecting', plan: null })), 'nothing runs while the file is read');
  assert.ok(!stopAsks(job({ kind: 'export', state: 'running', plan: null })));
});

test('the tree reads the database again after an import seen running has ended, where something may have changed', () => {
  const running = job({ state: 'running' });
  assert.ok(treeAfter(running, job({ state: 'done' })));
  assert.ok(treeAfter(running, job({ state: 'failed' })));
  assert.ok(treeAfter(running, job({ state: 'failed', error: { code: 'not_stopped', message: '', state: '', fix: '', program: '', found: '', least: '', details: [] } })));
  assert.ok(treeAfter(job({ state: 'running', plan: plan(false) }), job({ state: 'cancelled', plan: plan(false) })), 'cancelled where what ran is kept');
  assert.ok(!treeAfter(running, job({ state: 'cancelled', plan: plan(true) })), 'cancelled where nothing is kept');
  assert.ok(!treeAfter(running, job({ state: 'running' })));
  assert.ok(!treeAfter(job({ state: 'ready' }), job({ state: 'done' })), 'not seen running: no claim');
  assert.ok(!treeAfter(null, job({ state: 'done' })));
  assert.ok(!treeAfter(job({ kind: 'export', state: 'running' }), job({ kind: 'export', state: 'done' })), 'an export changes no database');
});

test('a file past the program\'s bound, or an empty one, is refused before it is sent', () => {
  assert.ok(tooLarge(11, 10));
  assert.ok(!tooLarge(10, 10));
  assert.ok(!tooLarge(10, null));
  assert.ok(!tooLarge(10, 0));
  assert.equal(sendBlocked(0, 10), 'empty', 'the program refuses an empty file: it is not sent');
  assert.equal(sendBlocked(0, null), 'empty');
  assert.equal(sendBlocked(11, 10), 'too_large');
  assert.equal(sendBlocked(10, 10), null);
  assert.equal(sendBlocked(1, undefined), null);
});

test('an import whose file is arriving is said as that, and its job Stop is not offered', () => {
  const coming = job({ state: 'inspecting', file: null, inspection: null, plan: null, confirmation: '' });
  assert.ok(arriving(coming));
  assert.equal(saidOf(coming), 'arriving', 'not said as the file being read');
  assert.ok(!canStop(coming), 'the program cannot stop a file that is arriving (wrong_state): it is stopped where it is sent');
  assert.ok(!canRemove(coming) && !canCancel(coming));
  const read = job({ state: 'inspecting', inspection: null, plan: null, confirmation: '' });
  assert.ok(!arriving(read), 'with its file in, it is being read');
  assert.equal(saidOf(read), 'inspecting');
  assert.ok(canStop(read));
  assert.ok(!arriving(job({ kind: 'export', state: 'inspecting', file: null })), 'an export has no file arriving');
  assert.ok(!arriving(job({ state: 'awaiting_file', file: null })));

  // A stop answered wrong_state on an inspecting job: its file may be arriving from another window, or it just changed.
  assert.ok(stopMetArriving(job({ state: 'inspecting' }), 'wrong_state'));
  assert.ok(stopMetArriving(coming, 'wrong_state'));
  assert.ok(!stopMetArriving(job({ state: 'running' }), 'wrong_state'), 'elsewhere the general sentence');
  assert.ok(!stopMetArriving(job({ state: 'inspecting' }), 'not_found'));
});

test('after this tab stopped its sending: a verdict only from a reading asked since the stop that succeeded and no longer says arriving', () => {
  const awaiting = job({ state: 'awaiting_file', file: null, inspection: null, plan: null, confirmation: '' });
  const coming = job({ state: 'inspecting', file: null, inspection: null, plan: null, confirmation: '' });
  for (const timeUp of [false, true]) {
    // A reading that succeeded: it decides, whether or not the wait is over.
    assert.equal(afterStoppedSending(awaiting, timeUp), 'stopped', `waits for its file again (time up: ${timeUp})`);
    for (const s of ['inspecting', 'ready', 'refused', 'running', 'done', 'failed'] as const) {
      assert.equal(afterStoppedSending(job({ state: s }), timeUp), 'went_on', `${s}: the whole file had arrived (time up: ${timeUp})`);
    }
    assert.equal(afterStoppedSending(job({ state: 'cancelled' }), timeUp), 'none', 'cancelled since: its own state says it, nothing of the sending');
    assert.equal(afterStoppedSending('gone', timeUp), 'none', 'a job that is gone says so itself');
  }
  // Still arriving, a failed reading, or none yet: being confirmed while the wait lasts; not known once it is over.
  for (const open of [coming, 'failed', null] as const) {
    assert.equal(afterStoppedSending(open, false), 'confirming', `${JSON.stringify(open === null || open === 'failed' ? open : 'arriving')} within the wait`);
    assert.equal(afterStoppedSending(open, true), 'unknown', `${JSON.stringify(open === null || open === 'failed' ? open : 'arriving')} when the wait is over: never said as went on`);
  }
  // An export has no file arriving: any reading of it decides.
  assert.equal(afterStoppedSending(job({ kind: 'export', state: 'inspecting', file: null }), true), 'went_on');
});

test('a job\'s file is named from the job\'s own reading; the chosen file\'s name only while it is the file this tab sent and the program took', () => {
  const j = job({ file: { name: 'import-0123456789ab', size: 10, sha256: 'ab', compressed: false } });
  assert.equal(fileNameOf(j, null), 'import-0123456789ab');
  assert.equal(fileNameOf(j, { job: j.id, name: 'mine.sql', size: 10 }), 'mine.sql');
  assert.equal(fileNameOf(j, { job: j.id, name: 'mine.sql', size: 11 }), 'import-0123456789ab', 'another size: not the file the job holds');
  assert.equal(fileNameOf(j, { job: 'another', name: 'mine.sql', size: 10 }), 'import-0123456789ab', 'sent to another job');
  assert.equal(fileNameOf(job({ file: null }), { job: j.id, name: 'mine.sql', size: 10 }), '', 'no file in the job: no name');
});

test('only plan_changed carries the note that what would run changed; wrong_confirmation says its own words', () => {
  assert.ok(nothingRanNote('plan_changed'));
  assert.ok(!nothingRanNote('wrong_confirmation'));
  assert.ok(!nothingRanNote('wrong_state'));
});

test('the confirmation window holds the reading it was opened with; a run sends that confirmation, and none once the reading differs', () => {
  const ready = job();
  const opened = openedOf(ready);
  assert.ok(stillOpened(opened, ready));
  assert.deepEqual(runToSend(ready, opened), { confirmation: 'conf-1' });
  assert.deepEqual(runToSend(job(), opened), { confirmation: 'conf-1' }, 'an equal reading read again still runs');

  const otherConf = job({ confirmation: 'conf-2' });
  assert.ok(!stillOpened(opened, otherConf));
  assert.equal(runToSend(otherConf, opened), null, 'a new confirmation: the window must be opened anew');
  const otherPlan = job({ plan: plan(false) });
  assert.ok(!stillOpened(opened, otherPlan));
  assert.equal(runToSend(otherPlan, opened), null, 'a new plan under the same confirmation is not run either');

  assert.equal(runToSend(job({ state: 'running' }), opened), null, 'canRun is checked again at the run: the same plan running is not run again');
  assert.equal(runToSend(job({ confirmation: '' }), openedOf(job({ confirmation: '' }))), null);
  assert.equal(runToSend(null, opened), null);
  assert.equal(runToSend(ready, null), null, 'no window opened: nothing is sent');
});

test('the confirmation window says why it confirms nothing: the job gone, its reading changed, or it may no longer run', () => {
  const ready = job();
  const opened = openedOf(ready);
  assert.equal(confirmSays(ready, opened), null, 'it confirms what it shows');
  assert.equal(confirmSays(null, opened), 'gone', 'the job is no longer there: said, not left disabled without a word');
  assert.equal(confirmSays(job({ confirmation: 'conf-2' }), opened), 'changed');
  assert.equal(confirmSays(job({ plan: plan(false) }), opened), 'changed');
  assert.equal(confirmSays(job({ state: 'running' }), opened), 'cannot');
  // Whenever the window says nothing, a run is sent; whenever it says something, none is.
  for (const j of [ready, null, job({ confirmation: 'conf-2' }), job({ state: 'running' }), job({ state: 'done' })]) {
    assert.equal(confirmSays(j, opened) === null, runToSend(j, opened) !== null, JSON.stringify(j?.state ?? null));
  }
});

test('a chosen table is named with the containers below its database, as the start form names it', () => {
  assert.deepEqual(tableLabel({ path: ['db', 'public'], name: 'items' }, ['db']), { below: 'public', name: 'items' });
  assert.deepEqual(tableLabel({ path: ['db'], name: 'items' }, ['db']), { below: '', name: 'items' });
  assert.deepEqual(tableLabel({ path: ['other', 's'], name: 't' }, ['db']), { below: '', name: 't' }, 'a path not under the database names no container');
  assert.deepEqual(tableLabel({ path: ['db', 'a', 'b'], name: 't' }, ['db']), { below: 'a › b', name: 't' });
});

test('a saved file\'s name is taken by the rule the answer\'s offered name is read with', () => {
  assert.equal(safeFileName('export-0123456789ab.sql.gz'), 'export-0123456789ab.sql.gz');
  for (const bad of ['', '../x.sql', 'a b.sql', 'a/b', 'a\\b', 'name"x', 'x'.repeat(129), 'ç.sql', '.', '..', '.hidden', '.sql', '-x.sql', '--help']) assert.equal(safeFileName(bad), '', JSON.stringify(bad));
  for (const good of ['export-0123456789ab.sql', 'import-0123456789ab', 'a', '9.sql', 'a..b']) assert.equal(safeFileName(good), good, good);
  assert.equal(safeFileName('x'.repeat(128)), 'x'.repeat(128));
});

const toggle = (key: string, def = ''): Field => ({ key, kind: 'toggle', label: `l.${key}`, help: '', required: false, default: def, choices: [], shown_when: null });

test('a form starts with each field\'s default and sends the values of the fields shown', () => {
  const fields: Field[] = [
    toggle('drop_first', 'false'),
    toggle('routines', 'true'),
    toggle('bare'),
    { key: 'mode', kind: 'choice', label: 'l', help: '', required: false, default: '', choices: [{ value: 'a', label: 'la' }, { value: 'b', label: 'lb' }], shown_when: null },
    { ...toggle('only_b'), shown_when: { key: 'mode', values: ['b'] } },
  ];
  const start = startValues(fields);
  assert.deepEqual(start, { drop_first: 'false', routines: 'true', bare: 'false', mode: 'a', only_b: 'false' });
  assert.deepEqual(shownFields(fields, start).map((f) => f.key), ['drop_first', 'routines', 'bare', 'mode']);
  assert.deepEqual(optionsOf(fields, start), { drop_first: 'false', routines: 'true', bare: 'false', mode: 'a' }, 'a field not shown sends nothing');
  assert.deepEqual(optionsOf(fields, { ...start, mode: 'b', only_b: 'true' }).only_b, 'true');
});

test('the bodies of a start carry what the routes take', () => {
  assert.deepEqual(exportBody(['db'], 'data', null, true, { a: 'true' }), { path: ['db'], tables: [], content: 'data', compress: true, options: { a: 'true' } });
  assert.deepEqual(exportBody(['db'], 'both', [{ path: ['db', 's'], kind: 'table', name: 't' }], false, {}).tables, [{ path: ['db', 's'], kind: 'table', name: 't' }]);
  assert.deepEqual(importBody(['db'], {}), { path: ['db'], options: {} });
  assert.deepEqual(CONTENTS, ['both', 'structure', 'data']);
  assert.equal(jobPath('0123', '/file'), '/api/v1/transfers/0123/file');
  assert.equal(jobPath('a/b'), '/api/v1/transfers/a%2Fb');
});

test('the codes the page says in its own words', () => {
  assert.ok(routeCode('plan_changed'));
  assert.ok(routeCode('too_large'));
  assert.ok(!routeCode('permission_denied'));
  assert.ok(failureCode('not_stopped'));
  assert.ok(failureCode('privileged_user'));
  assert.ok(!failureCode('wrong_state'));
});

test('every state, failure, refusal of a route and content has its text in both languages', () => {
  const said: Said[] = ['awaiting_file', 'arriving', 'inspecting', 'ready', 'refused', 'running', 'done', 'failed', 'cancelled', 'not_stopped'];
  const keys = [
    ...said.map((s) => `xfer.state.${s}`),
    ...FAILURE_CODES.flatMap((c) => [`xfer.fail.${c}.title`, `xfer.fail.${c}.next`]),
    ...ROUTE_CODES.flatMap((c) => [`xfer.err.${c}.title`, `xfer.err.${c}.next`]),
    ...CONTENTS.map((c) => `xfer.content.${c}`),
    'xfer.client.blocked',
  ];
  // A client program the system does not let the tool start: a refusal of a route and a job's failure alike.
  for (const c of ['client_missing', 'client_blocked', 'client_old']) {
    assert.ok(routeCode(c), `route ${c}`);
    assert.ok(failureCode(c), `failure ${c}`);
  }
  // Said without advice to install: the program is there.
  for (const k of ['xfer.err.client_blocked.next', 'xfer.fail.client_blocked.next']) assert.doesNotMatch((en as Record<string, string>)[k]!, /\binstall\s+(it|them|the|a)\b/i, k);
  for (const k of keys) {
    assert.ok(k in en, `en ${k}`);
    assert.ok(k in tr, `tr ${k}`);
    assert.notEqual((tr as Record<string, string>)[k], (en as Record<string, string>)[k], `tr ${k} is Turkish`);
  }
});

test('every sentence of the export and import screens is written in Turkish, not copied from English', () => {
  const turkish: Record<string, string> = tr;
  const sentences = Object.entries(en).filter(([k, v]) => /^(xfer|jobs)\./.test(k) && v.includes(' '));
  assert.ok(sentences.length > 100, `the screens' sentences: ${sentences.length}`);
  for (const [k, v] of sentences) assert.notEqual(turkish[k], v, `tr ${k} is Turkish`);
});

test('the tables of a database are listed from the tree\'s reads, down to the driver\'s deepest level, page by page and within the bound', async () => {
  // Two levels (database, schema): the schemas are listed, then the tables of each.
  const asked: Array<{ path: string[]; kinds: string[] | null; after: string }> = [];
  const pages: Record<string, { objects: { name: string; kind: string; container: boolean }[]; more?: boolean }[]> = {
    db: [{ objects: [{ name: 'a', kind: 'schema', container: true }, { name: 'b', kind: 'schema', container: true }] }],
    'db/a': [{ objects: [{ name: 't1', kind: 'table', container: false }, { name: 'v', kind: 'view', container: false }], more: true }, { objects: [{ name: 't2', kind: 'table', container: false }] }],
    'db/b': [{ objects: [{ name: 't3', kind: 'table', container: false }] }],
  };
  const list = async (path: string[], kinds: string[] | null, after: string) => {
    asked.push({ path, kinds, after });
    const key = path.join('/');
    const n = asked.filter((a) => a.path.join('/') === key).length - 1;
    return pages[key]![n]!;
  };
  const out = await listTables(list, ['db'], 2, 1000);
  assert.deepEqual(out.tables.map((r) => `${r.path.join('.')}.${r.name}`), ['db.a.t1', 'db.a.t2', 'db.b.t3']);
  assert.equal(out.cut, false);
  assert.deepEqual(asked[0], { path: ['db'], kinds: null, after: '' });
  assert.deepEqual(asked[1], { path: ['db', 'a'], kinds: ['table'], after: '' });
  assert.deepEqual(asked[2], { path: ['db', 'a'], kinds: ['table'], after: 'v' }, 'the next page after the last name shown');

  // One level (database): its tables, and a bound that cuts.
  const one = await listTables(async () => ({ objects: [{ name: 'x', kind: 'table', container: false }, { name: 'y', kind: 'table', container: false }, { name: 'z', kind: 'table', container: false }] }), ['db'], 1, 2);
  assert.deepEqual(one.tables.map((r) => r.name), ['x', 'y']);
  assert.ok(one.cut);
  assert.deepEqual(one.tables[0], { path: ['db'], kind: 'table', name: 'x' });
});
