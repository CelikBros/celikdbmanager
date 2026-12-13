import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { join } from 'node:path';
import { fileURLToPath } from 'node:url';
import { test } from 'node:test';

import { en } from './en.ts';
import type { TextKey } from './i18n.ts';
import { PANEL_TEXTS, panelKey } from './panel.ts';
import { tr } from './tr.ts';

// In the panel way no text may lead the person to a route that way lacks:
// signing in here, the connections list, editing, saving or testing a
// connection, restarting the program, the setup code or the administrator
// password. Every text that says such a fix is either said otherwise there
// (panel.ts) or is shown only by a screen the panel way never shows.

const src = join(fileURLToPath(new URL('.', import.meta.url)), '..');
const read = (rel: string) => readFileSync(join(src, rel), 'utf8');

/** A fix that leads to a route or a thing the panel way does not have. */
const STANDALONE_EN =
  /sign in again|then sign in|\bsign out\b|edit the connection|test again|saved connection|saved password|restart the program|\{product\} is still running|list of connections|back to the list|setup code|administrator password|\+ button|password again/i;
const STANDALONE_TR =
  /yeniden giriş|giriş yapın|çıkış yap|bağlantıyı düzenle|yeniden sınayın|kayıtlı bağlantı|kayıtlı parola|programı yeniden başlat|hâlâ çalıştığına|bağlantı listesi|listeye dön|kurulum kodu|yönetici parolası|\+ düğme|parolayı yeniden yaz/i;

/** Screens and controls the panel way never shows (App.tsx, Shell.tsx). */
// The exports and imports (screens/Transfer.tsx, screens/Jobs.tsx): Shell.tsx
// shows them in the stand-alone way only, and no connection offers them in the panel way.
const STANDALONE_SCREEN_PREFIXES = ['setup.', 'signin.', 'form.', 'xfer.', 'jobs.'];
const STANDALONE_SCREEN_KEYS = new Set<string>([
  'action.sign_out', // the top bar's sign-out: not given in the panel way
  'ws.edit_connection', // ConnProblem's edit: onEdit is not given in the panel way
  'ws.back', // no screen uses it
  'start.lead', // StartPage; the panel way shows PanelStart
  'start.saved_n',
  'start.saved',
  'start.add_hint',
  'start.manage',
  'start.begin',
  'conn.empty.title', // the connections list and the stand-alone start page
  'conn.delete.body',
  'ended.next', // SignIn only; the panel way shows PanelOut
  'ended.other.why',
  'ended.no_answer.next',
  'ended.self.title',
  'ended.self_failed.title',
  'ended.self_failed.why',
  'ended.self_failed.next',
]);

const standaloneScreen = (k: string) => STANDALONE_SCREEN_KEYS.has(k) || STANDALONE_SCREEN_PREFIXES.some((p) => k.startsWith(p));

const keys = Object.keys(en) as TextKey[];

test('every text said otherwise in the panel way has its panel text in both languages, and a different one', () => {
  for (const [from, to] of Object.entries(PANEL_TEXTS) as [TextKey, TextKey][]) {
    assert.ok(from in en, `${from} is a text of the screens`);
    assert.ok(to in en && to in tr, `${to} exists in both languages`);
    assert.ok(to.startsWith('panel.'), `${from} is said with a panel text, not ${to}`);
    assert.notEqual(en[to], en[from], from);
    assert.notEqual(tr[to], tr[from], from);
    assert.equal(panelKey(from), to);
  }
  assert.equal(panelKey('action.cancel'), 'action.cancel', 'a text with no stand-alone fix stays as it is');
});

test('no text the panel way can show leads to a route that way lacks, in English or in Turkish', () => {
  const missing: string[] = [];
  for (const k of keys) {
    if (k in PANEL_TEXTS || standaloneScreen(k)) continue;
    if (STANDALONE_EN.test(en[k])) missing.push(`en ${k}: ${en[k]}`);
    if (STANDALONE_TR.test(tr[k])) missing.push(`tr ${k}: ${tr[k]}`);
  }
  assert.deepEqual(missing, [], 'say these with the panel way\'s fix in panel.ts, or show them only in the stand-alone way');
});

test('the panel texts themselves name no stand-alone fix', () => {
  for (const k of keys.filter((k) => k.startsWith('panel.'))) {
    assert.doesNotMatch(en[k], STANDALONE_EN, `en ${k}`);
    assert.doesNotMatch(tr[k], STANDALONE_TR, `tr ${k}`);
  }
});

test('the phrases are found where the stand-alone way says them (the check is not empty)', () => {
  for (const k of ['err.tool.sign_in_required.next', 'tree.no_connections', 'err.tool.internal_error.next', 'err.tool.no_answer.next', 'err.tool.record_damaged.next'] as TextKey[]) {
    assert.match(en[k], STANDALONE_EN, `en ${k}`);
    assert.match(tr[k], STANDALONE_TR, `tr ${k}`);
  }
});

test('the panel way\'s own screens use no text of the stand-alone screens', () => {
  const panelSources = [read('screens/PanelOut.tsx'), read('ui/PanelBack.tsx')];
  const start = read('screens/StartPage.tsx');
  const from = start.indexOf('export function PanelStart');
  assert.ok(from >= 0);
  const end = start.indexOf('\nexport function', from + 1);
  panelSources.push(start.slice(from, end < 0 ? undefined : end));
  for (const s of panelSources) {
    for (const m of s.matchAll(/t\('([a-z_.]+)'/g)) assert.ok(!standaloneScreen(m[1]!), `${m[1]} is a stand-alone screen's text`);
  }
});

test('the provider says every text through the panel map in the panel way, and only there', () => {
  const ctx = read('i18n/context.tsx');
  assert.match(ctx, /way === 'panel' \? \(key, vars\) => translate\(lang, panelKey\(key\), vars\) : \(key, vars\) => translate\(lang, key, vars\)/);
  // No screen goes around the provider to the catalogues.
  for (const file of ['app/Shell.tsx', 'screens/Explorer.tsx', 'screens/ConnProblem.tsx', 'screens/PanelOut.tsx', 'screens/StartPage.tsx']) {
    assert.doesNotMatch(read(file), /\btranslate\(/, file);
  }
});
