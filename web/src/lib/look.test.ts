import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { test } from 'node:test';
import { runInNewContext } from 'node:vm';

import { effectiveLang, effectiveLook } from './look.ts';

// Acceptance cases taken from the owner's catalogue, entry M (bioexamine,
// frontend/src/workspace/gorunum/gorunum.test.ts): the before-paint script and
// the module decide the same; every look defines the same tokens; components
// use no literal colour; text contrast at least 4.5:1 in every look.

const read = (rel: string) => readFileSync(new URL(rel, import.meta.url), 'utf8');
const beforePaint = read('../../public/look.js');
const tokensCss = read('../styles/tokens.css');
const appCss = read('../styles/app.css');

function runScript(stored: { look?: string | null; lang?: string | null }, dark: boolean, browser: string) {
  const attrs: Record<string, string> = {};
  const window = {
    localStorage: { getItem: (k: string) => (k === 'cdm.look' ? (stored.look ?? null) : k === 'cdm.lang' ? (stored.lang ?? null) : null) },
    matchMedia: () => ({ matches: dark }),
    navigator: { language: browser },
  };
  const document = { documentElement: { setAttribute: (k: string, v: string) => void (attrs[k] = v) } };
  runInNewContext(beforePaint, { window, document });
  return attrs;
}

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
  assert.deepEqual(attrs, { 'data-look': 'dark', lang: 'tr' });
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

// Every text colour on every ground the layout puts it on.
const PAIRS: Array<[string, string[]]> = [
  ['--text', ['--bg', '--surface', '--surface-2', '--surface-3', '--selected', '--accent-soft', '--code-bg', '--danger-soft', '--warn-soft', '--ok-soft']],
  ['--text-muted', ['--bg', '--surface', '--surface-2', '--surface-3', '--code-bg', '--danger-soft', '--warn-soft', '--ok-soft', '--selected']],
  ['--accent', ['--surface', '--bg']],
  ['--accent-text', ['--accent', '--accent-hover']],
  ['--danger', ['--surface', '--danger-soft']],
  ['--danger-text', ['--danger', '--danger-hover']],
  ['--warn', ['--warn-soft', '--surface']],
  ['--ok', ['--ok-soft', '--surface']],
  ['--null-text', ['--null-bg']],
  ['--mark-text', ['--mark-bg']],
];

test('text contrast is at least 4.5:1 in both looks', () => {
  const lows: string[] = [];
  for (const [name, set] of [['light', light], ['dark', dark]] as const) {
    for (const [fg, grounds] of PAIRS) {
      for (const bg of grounds) {
        const ratio = contrast(set.get(fg)!, set.get(bg)!);
        if (ratio < 4.5) lows.push(`${name}: ${fg} on ${bg} = ${ratio.toFixed(2)}`);
      }
    }
  }
  assert.deepEqual(lows, []);
});
