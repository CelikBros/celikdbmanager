import assert from 'node:assert/strict';
import { existsSync, readdirSync, readFileSync, statSync } from 'node:fs';
import { join } from 'node:path';
import { fileURLToPath } from 'node:url';
import { test } from 'node:test';

// The page shows other people's data: whatever comes from a database or an
// engine is shown as text, and the page itself loads nothing from elsewhere.
// These checks read the source and the built screens.

const root = fileURLToPath(new URL('..', import.meta.url));
const src = join(root, 'src');
const dist = join(root, '..', 'internal', 'webui', 'dist');

function files(dir: string, ext: RegExp): string[] {
  if (!existsSync(dir)) return [];
  return readdirSync(dir).flatMap((name) => {
    const p = join(dir, name);
    if (statSync(p).isDirectory()) return files(p, ext);
    return ext.test(p) ? [p] : [];
  });
}

const code = files(src, /\.(ts|tsx)$/)
  .filter((p) => !p.endsWith('.test.ts'))
  .map((p) => ({ p, text: readFileSync(p, 'utf8').replace(/\/\/.*$/gm, '').replace(/\/\*[\s\S]*?\*\//g, '') }));

test('nothing from a database is read as markup, address or code', () => {
  for (const { p, text } of code) {
    assert.doesNotMatch(text, /dangerouslySetInnerHTML|\.innerHTML|\.outerHTML|insertAdjacentHTML|document\.write/, p);
    assert.doesNotMatch(text, /\beval\s*\(|new Function\s*\(|setTimeout\(\s*['"`]/, p);
    assert.doesNotMatch(text, /\bhref=\{|\bsrc=\{|window\.open\(|location\.(href|assign|replace)/, `${p}: an address made from data`);
  }
});

test('no browser dialog anywhere: the tool asks in its own window', () => {
  for (const { p, text } of code) assert.doesNotMatch(text, /\b(window\.)?(alert|confirm|prompt)\s*\(/, p);
});

test('nothing is written to the console, and the page key goes only to session storage', () => {
  for (const { p, text } of code) {
    assert.doesNotMatch(text, /\bconsole\./, p);
    for (const m of text.matchAll(/localStorage[^;]*?(setItem|getItem)\(([^,)]+)/g)) assert.fail(`${p}: localStorage used directly with ${m[2]}`);
  }
  const look = readFileSync(join(src, 'lib', 'look.ts'), 'utf8');
  assert.match(look, /LOOK_STORAGE = 'cdm\.look'/);
  assert.match(look, /LANG_STORAGE = 'cdm\.lang'/);
  const api = code.find((c) => c.p.endsWith(join('lib', 'api.ts')))!.text;
  assert.match(api, /window\.sessionStorage/);
  assert.doesNotMatch(api, /localStorage/);
  // Only look.ts touches localStorage, and only with its two keys.
  for (const { p, text } of code) if (!p.endsWith('look.ts')) assert.doesNotMatch(text, /localStorage/, p);
});

test('the source names no other site', () => {
  for (const { p, text } of code) assert.doesNotMatch(text, /https?:\/\/|\/\/[a-z0-9-]+\.[a-z]{2,}\//i, p);
  const html = readFileSync(join(root, 'index.html'), 'utf8');
  assert.doesNotMatch(html, /https?:\/\//);
});

test('the built screens load nothing from another site and hold no inline script or style', { skip: !existsSync(join(dist, 'index.html')) && 'not built' }, () => {
  const html = readFileSync(join(dist, 'index.html'), 'utf8');
  assert.doesNotMatch(html, /<script(?![^>]*\bsrc=)[^>]*>/, 'an inline script');
  assert.doesNotMatch(html, /<style|\sstyle=/, 'an inline style');
  for (const p of files(dist, /\.(html|js|css|svg)$/)) {
    const text = readFileSync(p, 'utf8');
    // Addresses inside the bundled libraries' messages and XML namespaces
    // are not requests; anything the page would fetch is.
    assert.doesNotMatch(text, /(src|href)\s*=\s*["']https?:/, p);
    assert.doesNotMatch(text, /@import\s+url\(\s*["']?https?:|url\(\s*["']?https?:/, p);
    assert.doesNotMatch(text, /fetch\(\s*["'`]https?:/, p);
  }
});
