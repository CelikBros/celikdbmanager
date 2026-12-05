import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { test } from 'node:test';
import { runInNewContext } from 'node:vm';

import { effectiveDensity, effectiveLang, effectiveLook } from './look.ts';

// Acceptance cases taken from the owner's catalogue, entry M (bioexamine,
// frontend/src/workspace/gorunum/gorunum.test.ts): the before-paint script and
// the module decide the same; every look defines the same tokens; components
// use no literal colour; text contrast at least 4.5:1 in every look.

const read = (rel: string) => readFileSync(new URL(rel, import.meta.url), 'utf8');
const beforePaint = read('../../public/look.js');
const tokensCss = read('../styles/tokens.css');
const appCss = read('../styles/app.css');

function runScript(stored: { look?: string | null; lang?: string | null; density?: string | null }, dark: boolean, browser: string) {
  const attrs: Record<string, string> = {};
  const window = {
    localStorage: {
      getItem: (k: string) => (k === 'cdm.look' ? (stored.look ?? null) : k === 'cdm.lang' ? (stored.lang ?? null) : k === 'cdm.density' ? (stored.density ?? null) : null),
    },
    matchMedia: () => ({ matches: dark }),
    navigator: { language: browser },
  };
  const document = { documentElement: { setAttribute: (k: string, v: string) => void (attrs[k] = v) } };
  runInNewContext(beforePaint, { window, document });
  return attrs;
}

test('the before-paint script and the module choose the same density', () => {
  for (const density of [null, 'dense', 'roomy', 'calm', '', 'ROOMY']) {
    const got = runScript({ density }, false, 'en');
    assert.equal(got['data-density'], effectiveDensity(density), `density ${density}`);
  }
  assert.equal(effectiveDensity(null), 'dense');
  assert.equal(effectiveDensity('roomy'), 'roomy');
});

test('the before-paint script and the module choose the same look and language', () => {
  for (const look of [null, 'light', 'dark', 'pink', '']) {
    for (const dark of [false, true]) {
      for (const lang of [null, 'en', 'tr', 'de']) {
        for (const browser of ['en-GB', 'tr-TR', 'tr', 'de-DE', '']) {
          const got = runScript({ look, lang }, dark, browser);
          assert.equal(got['data-look'], effectiveLook(look, dark), `look ${look} dark ${dark}`);
          assert.equal(got.lang, effectiveLang(lang, browser), `lang ${lang} browser ${browser}`);
        }
      }
    }
  }
});

test('the before-paint script survives storage that refuses to be read', () => {
  const attrs: Record<string, string> = {};
  const window = {
    get localStorage(): never {
      throw new Error('denied');
    },
    matchMedia: () => ({ matches: true }),
    navigator: { language: 'tr' },
  };
  runInNewContext(beforePaint, { window, document: { documentElement: { setAttribute: (k: string, v: string) => void (attrs[k] = v) } } });
  assert.deepEqual(attrs, { 'data-look': 'dark', 'data-density': 'dense', lang: 'tr' });
});

const noComments = (s: string) => s.replace(/\/\*[\s\S]*?\*\//g, '');

function block(selector: RegExp): Map<string, string> {
  const css = noComments(tokensCss);
  const m = selector.exec(css);
  assert.ok(m, `no block ${selector}`);
  const start = css.indexOf('{', m.index);
  const body = css.slice(start + 1, css.indexOf('}', start));
  return new Map([...body.matchAll(/(--[a-z0-9-]+)\s*:\s*([^;]+);/g)].map((x) => [x[1]!, x[2]!.trim()]));
}

const light = block(/html\[data-look='light'\]\s*\{/);
const dark = block(/html\[data-look='dark'\]\s*\{/);

test('both looks define the same tokens', () => {
  assert.deepEqual([...light.keys()].sort(), [...dark.keys()].sort());
  assert.ok(light.size >= 20);
});

test('the layout uses no literal colour and no rounded corner', () => {
  const css = noComments(appCss);
  assert.doesNotMatch(css, /#[0-9a-fA-F]{3,8}\b/, 'a hex colour in app.css');
  assert.doesNotMatch(css, /\b(rgb|rgba|hsl|hsla|oklch|lab|lch)\(/, 'a colour function in app.css');
  assert.doesNotMatch(css, /(?<![-\w])(white|black|red|green|blue|gray|grey|yellow|orange)(?![-\w])/, 'a named colour in app.css');
  assert.doesNotMatch(css, /border-radius\s*:(?!\s*var\(--radius\))/, 'a radius other than the token');
  assert.match(noComments(tokensCss), /--radius:\s*0;/);
});

test('the layout uses only tokens that exist', () => {
  const css = noComments(appCss);
  const defined = new Set([...noComments(tokensCss).matchAll(/(--[a-z0-9-]+)\s*:/g), ...css.matchAll(/(--[a-z0-9-]+)\s*:/g)].map((m) => m[1]!));
  const missing = [...new Set([...css.matchAll(/var\((--[a-z0-9-]+)/g)].map((m) => m[1]!))].filter((v) => !defined.has(v));
  assert.deepEqual(missing, []);
});

function rgb(hex: string): [number, number, number] {
  const h = hex.replace('#', '');
  return [0, 2, 4].map((i) => parseInt(h.slice(i, i + 2), 16)) as [number, number, number];
}

function luminance(hex: string): number {
  const [r, g, b] = rgb(hex).map((c) => {
    const s = c / 255;
    return s <= 0.03928 ? s / 12.92 : ((s + 0.055) / 1.055) ** 2.4;
  }) as [number, number, number];
  return 0.2126 * r + 0.7152 * g + 0.0722 * b;
}

function contrast(a: string, b: string): number {
  const [x, y] = [luminance(a), luminance(b)].sort((p, q) => q - p) as [number, number];
  return (x + 0.05) / (y + 0.05);
}

// Every text colour on every ground the layout puts it on (4.5:1), and every
// outline and icon tint on the grounds it stands on (3:1). The pairs are those
// the approved design was checked with (design proposal of 5 December 2026,
// contrast.mjs), and the ones this layout adds.
const SURFACES = ['--surface', '--chrome', '--surface-2', '--raised', '--row-alt', '--field', '--hover', '--bg'];
const TEXT_PAIRS: Array<[string, string]> = [
  ...SURFACES.flatMap((s) => ['--text', '--text-muted', '--text-faint', '--accent'].map((f): [string, string] => [f, s])),
  ...['--surface', '--row-alt', '--surface-2', '--raised'].flatMap((s) =>
    ['--null', '--danger', '--warn', '--ok', '--syn-kw', '--syn-type', '--syn-str', '--syn-num', '--syn-com', '--syn-fn', '--syn-punct'].map((f): [string, string] => [f, s]),
  ),
  ['--text', '--syn-mark'], ['--syn-kw', '--syn-mark'], ['--syn-str', '--syn-mark'], ['--text-faint', '--syn-mark'],
  ['--selected-text', '--selected'], ['--text', '--selected-idle'], ['--text-muted', '--selected-idle'], ['--text-faint', '--selected-idle'],
  ['--accent', '--accent-soft'], ['--text', '--accent-soft'],
  ['--accent-bg-text', '--accent-bg'], ['--danger-bg-text', '--danger-bg'],
  ['--danger', '--danger-soft'], ['--text', '--danger-soft'], ['--text-muted', '--danger-soft'],
  ['--warn', '--warn-soft'], ['--text', '--warn-soft'], ['--text-muted', '--warn-soft'],
  ['--ok', '--ok-soft'], ['--text', '--ok-soft'], ['--text-muted', '--ok-soft'],
  ['--eng-1-text', '--eng-1-bg'], ['--eng-2-text', '--eng-2-bg'], ['--eng-3-text', '--eng-3-bg'],
];
const UI_PAIRS: Array<[string, string]> = [
  ...['--surface', '--chrome', '--field', '--raised'].flatMap((s): Array<[string, string]> => [['--border-strong', s], ['--focus', s]]),
  ...[...dark.keys()].filter((k) => k.startsWith('--k-')).flatMap((k): Array<[string, string]> => [[k, '--surface'], [k, '--chrome']]),
];

test('text contrast is at least 4.5:1, outlines and icon tints 3:1, in both looks', () => {
  const lows: string[] = [];
  for (const [name, set] of [['light', light], ['dark', dark]] as const) {
    for (const [pairs, min] of [[TEXT_PAIRS, 4.5], [UI_PAIRS, 3]] as const) {
      for (const [fg, bg] of pairs) {
        const a = set.get(fg);
        const b = set.get(bg);
        if (!a || !b) {
          lows.push(`${name}: ${fg} or ${bg} is missing`);
          continue;
        }
        const ratio = contrast(a, b);
        if (ratio < min) lows.push(`${name}: ${fg} on ${bg} = ${ratio.toFixed(2)} (needs ${min})`);
      }
    }
  }
  assert.deepEqual(lows, []);
});

test('the dense and the roomy layout set the same sizes', () => {
  const css = noComments(tokensCss);
  const sizes = (re: RegExp) => {
    const m = re.exec(css);
    assert.ok(m, `no block ${re}`);
    const start = css.indexOf('{', m.index);
    return [...css.slice(start + 1, css.indexOf('}', start)).matchAll(/(--[a-z0-9-]+)\s*:/g)].map((x) => x[1]!).sort();
  };
  const roomy = sizes(/html\[data-density='roomy'\]\s*\{/);
  const dense = sizes(/:root\s*\{\s*--font/);
  for (const k of roomy) assert.ok(dense.includes(k), `${k} has no dense value`);
  assert.ok(roomy.length >= 10);
});
