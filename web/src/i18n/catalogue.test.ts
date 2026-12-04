import assert from 'node:assert/strict';
import { readdirSync, readFileSync, statSync } from 'node:fs';
import { join } from 'node:path';
import { fileURLToPath } from 'node:url';
import { test } from 'node:test';

import { allExplainKeys } from '../lib/explain.ts';
import { en } from './en.ts';
import { catalogues, fill, placeholders, translate } from './i18n.ts';
import { tr } from './tr.ts';

// Rules for the text catalogues, after the owner's catalogue, entry D
// (celikpanel web/tests/deletion-guide-alpha133.test.mjs and
// kit-rows-alpha132.test.mjs): every key in both languages, no unfilled
// placeholder, no command or private path in a sentence for a person.

const keys = Object.keys(en) as (keyof typeof en)[];

test('every key has a text in English and in Turkish, and nothing else exists', () => {
  assert.deepEqual(Object.keys(tr).sort(), [...keys].sort());
  for (const k of keys) {
    assert.ok(en[k].trim() !== '', `en ${k} is empty`);
    assert.ok(tr[k].trim() !== '', `tr ${k} is empty`);
  }
});

test('both languages use the same placeholders', () => {
  for (const k of keys) assert.deepEqual(placeholders(tr[k]), placeholders(en[k]), k);
});

test('no text is left with an unfilled placeholder when its values are given', () => {
  for (const lang of ['en', 'tr'] as const) {
    for (const k of keys) {
      const vars = Object.fromEntries(placeholders(en[k]).map((p) => [p, 'X']));
      assert.doesNotMatch(translate(lang, k, vars), /\{[a-z_]+\}/, `${lang} ${k}`);
    }
  }
  assert.equal(fill('{a} and {b}', { a: 1 }), '1 and {b}', 'a missing value stays visible, never silently empty');
});

test('every guidance a failure can get exists, in both languages', () => {
  for (const k of allExplainKeys()) {
    assert.ok(k in catalogues.en, `en ${k}`);
    assert.ok(k in catalogues.tr, `tr ${k}`);
  }
});

test('sentences for a person carry no command, private path or jargon', () => {
  for (const [lang, cat] of [['en', en], ['tr', tr]] as const) {
    for (const k of keys) {
      const text = cat[k];
      assert.doesNotMatch(text, /\bsudo\b|journalctl|\/var\/|\/etc\/|systemctl|stack trace|null pointer|HTTP \d{3}|\b(GET|POST|PUT|DELETE) \//, `${lang} ${k}`);
    }
  }
});

test('Turkish texts are written with Turkish letters', () => {
  const all = Object.values(tr).join(' ');
  for (const letter of ['ı', 'İ', 'ş', 'ğ', 'ü', 'ö', 'ç']) assert.ok(all.includes(letter), `no ${letter} anywhere`);
  // Common words written without their letters would read as mistakes.
  assert.doesNotMatch(all, /\b(Baglanti|baglanti|Sifre|sifre|Giris|giris|Cikis|cikis|degil|Kullanici|kullanici|Veritabani|veritabani)\b/);
});

test('each screen text names only what this version does', () => {
  // A rule from the project: say plainly what the product does today. Words
  // for features this version does not have must not appear.
  for (const [lang, cat] of [['en', en], ['tr', tr]] as const) {
    for (const k of keys) assert.doesNotMatch(cat[k], /\b(coming soon|yakında|premium|pro version|paid)\b/i, `${lang} ${k}`);
  }
});

// The screens' source holds no product text outside the catalogues except the
// two language names, so that every text exists in both languages.
const srcDir = fileURLToPath(new URL('..', import.meta.url));
function sources(dir: string): string[] {
  return readdirSync(dir).flatMap((name) => {
    const p = join(dir, name);
    if (statSync(p).isDirectory()) return sources(p);
    return p.endsWith('.tsx') ? [p] : [];
  });
}

test('the screens write no sentence of their own outside the catalogues', () => {
  const allowed = new Set(['English', 'Türkçe', 'NULL', '—', '/']);
  for (const file of sources(srcDir)) {
    const code = readFileSync(file, 'utf8').replace(/\/\/.*$/gm, '').replace(/\/\*[\s\S]*?\*\//g, '');
    for (const m of code.matchAll(/(?<![=-])>\s*([^<>{}\n]*[A-Za-zÇĞİÖŞÜçğıöşü][^<>{}\n]*?)\s*</g)) {
      const text = m[1]!.trim();
      if (text === '' || allowed.has(text) || /^[=&|?:()!.,\s]+/.test(text)) continue;
      // Generic type arguments such as <string> are not text.
      if (/^[A-Za-z]+(\[\])?$/.test(text) && /<[A-Za-z]+(\[\])?>/.test(m[0])) continue;
      assert.fail(`${file}: a text outside the catalogues: "${text}"`);
    }
  }
});
