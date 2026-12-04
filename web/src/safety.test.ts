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

/**
 * The source without its comments. Quotes and template literals are followed,
 * so that "//" inside a string (an address) is kept, not taken for a comment;
 * a regular expression literal is read as code, so a "//" in one ends its
 * line's check (the patterns here never hold one).
 */
function stripComments(text: string): string {
  let out = '';
  let i = 0;
  while (i < text.length) {
    const ch = text[i]!;
    const next = text[i + 1];
    if (ch === '/' && next === '/') {
      while (i < text.length && text[i] !== '\n') i++;
      continue;
    }
    if (ch === '/' && next === '*') {
      const end = text.indexOf('*/', i + 2);
      i = end < 0 ? text.length : end + 2;
      continue;
    }
    if (ch === "'" || ch === '"' || ch === '`') {
      let j = i + 1;
      while (j < text.length && text[j] !== ch) {
        if (text[j] === '\\') j++;
        else if (ch !== '`' && text[j] === '\n') break;
        j++;
      }
      out += text.slice(i, j + 1);
      i = j + 1;
      continue;
    }
    out += ch;
    i++;
  }
  return out;
}

const code = files(src, /\.(ts|tsx)$/)
  .filter((p) => !p.endsWith('.test.ts'))
  .map((p) => ({ p, text: stripComments(readFileSync(p, 'utf8')) }));

/** An address of another site: with a scheme, or scheme-relative. */
const OTHER_SITE = /https?:\/\/|\/\/[a-z0-9-]+(?:\.[a-z0-9-]+)*\.[a-z]{2,}\//i;

test('nothing from a database is read as markup, address or code', () => {
  for (const { p, text } of code) {
    assert.doesNotMatch(text, /dangerouslySetInnerHTML|\.innerHTML|\.outerHTML|insertAdjacentHTML|document\.write/, p);
    assert.doesNotMatch(text, /\beval\s*\(|new Function\s*\(|setTimeout\(\s*['"`]/, p);
    assert.doesNotMatch(text, /\bhref=\{|\bsrc=\{|window\.open\(|location\.(href|assign|replace)/, `${p}: an address made from data`);
  }
});

/** Every JSX tag in a source: its name and the text between its name and its closing ">". */
function jsxTags(text: string): Array<{ name: string; attrs: string; at: number }> {
  const out: Array<{ name: string; attrs: string; at: number }> = [];
  for (const m of text.matchAll(/<([A-Za-z][\w.-]*)(?=[\s/>])/g)) {
    let depth = 0;
    let quote: string | null = null;
    let i = (m.index ?? 0) + m[0].length;
    for (; i < text.length; i++) {
      const ch = text[i]!;
      if (depth === 0 && quote) {
        if (ch === quote) quote = null;
        continue;
      }
      if (depth === 0 && (ch === '"' || ch === "'")) quote = ch;
      else if (ch === '{') depth++;
      else if (ch === '}') depth--;
      else if (depth === 0 && ch === '>') break;
    }
    out.push({ name: m[1]!, attrs: text.slice((m.index ?? 0) + m[0].length, i), at: m.index ?? 0 });
  }
  return out;
}

/** The attributes of a tag that take an expression: name={...}, and spreads {...x}. */
function expressionAttrs(attrs: string): { named: string[]; spreads: number } {
  const named: string[] = [];
  let spreads = 0;
  let depth = 0;
  let quote: string | null = null;
  for (let i = 0; i < attrs.length; i++) {
    const ch = attrs[i]!;
    if (depth === 0 && quote) {
      if (ch === quote) quote = null;
      continue;
    }
    if (depth === 0 && (ch === '"' || ch === "'")) {
      quote = ch;
      continue;
    }
    if (ch === '{') {
      if (depth === 0) {
        const before = /([A-Za-z_][\w-]*)\s*=\s*$/.exec(attrs.slice(0, i));
        if (before) named.push(before[1]!);
        else if (/^\{\s*\.\.\./.test(attrs.slice(i))) spreads++;
      }
      depth++;
    } else if (ch === '}') depth--;
  }
  return { named, spreads };
}

// Attributes that load or point somewhere, or that style an element.
const ADDRESS_OR_STYLE = new Set(['href', 'src', 'srcSet', 'srcDoc', 'action', 'formAction', 'poster', 'xlinkHref', 'ping', 'cite', 'manifest', 'data', 'style', 'background', 'dangerouslySetInnerHTML']);

test('no value reaches an element as a style or an address, directly or through a spread', () => {
  for (const { p, text } of code) {
    for (const tag of jsxTags(text)) {
      const { named, spreads } = expressionAttrs(tag.attrs);
      assert.equal(spreads, 0, `${p}: <${tag.name} {...}> spreads values into an element's properties`);
      // A native element (lower-case name) takes no address or style from an
      // expression; a literal like href="#main" is the page's own.
      if (/^[a-z]/.test(tag.name)) {
        for (const n of named) assert.ok(!ADDRESS_OR_STYLE.has(n), `${p}: <${tag.name} ${n}={...}> takes a style or an address from a value`);
        assert.doesNotMatch(tag.attrs, /\bstyle\s*=/, `${p}: <${tag.name} style=...>`);
      }
    }
    assert.doesNotMatch(text, /\.style\b|\bcssText\b|setProperty\(|insertRule\(|adoptedStyleSheets|new CSSStyleSheet/, `${p}: a style set from code`);
    assert.doesNotMatch(text, /setAttribute(NS)?\(\s*['"`](href|src|srcset|srcdoc|action|formaction|style|on\w+|xlink:href|data|poster|ping)['"`]/i, `${p}: an address, a style or a handler set from code`);
    assert.doesNotMatch(text, /\.(href|src|srcset|srcdoc|action|formAction|poster)\s*=[^=]/, `${p}: an address set from code`);
    assert.doesNotMatch(text, /\bcreateElement\s*\(|\bcloneElement\s*\(/, `${p}: an element made from code`);
  }
});

test('the checks above find what they look for', () => {
  const hits = (src: string) => {
    let n = 0;
    for (const tag of jsxTags(src)) {
      const { named, spreads } = expressionAttrs(tag.attrs);
      n += spreads;
      if (/^[a-z]/.test(tag.name)) n += named.filter((x) => ADDRESS_OR_STYLE.has(x)).length;
    }
    return n;
  };
  assert.equal(hits('<span style={{ background: v.text }}>x</span>'), 1);
  assert.equal(hits('<a {...{ href: v.text }}>x</a>'), 1);
  assert.equal(hits('<a {...props} className="x">x</a>'), 1);
  assert.equal(hits('<Cell {...cell} />'), 1);
  assert.equal(hits('<a href={v.text} onClick={() => go(a > b)}>x</a>'), 1);
  assert.equal(hits('<a className="skip" href="#main">x</a>'), 0);
  assert.equal(hits('<button onClick={() => setX({ ...x, a: 1 })} title={t("k")}>x</button>'), 0);
  assert.equal(hits('<ErrorGuide action={<button>x</button>} />'), 0, 'a component prop that is not an address');
});

test('the session hook holds no timer and sends nothing itself: lib/watch.ts does, under test', () => {
  const hook = code.find((c) => c.p.endsWith(join('app', 'session.ts')))!.text;
  assert.doesNotMatch(hook, /setTimeout|setInterval|requestAnimationFrame|\.post\(|\.get\(|fetch\(|sendBeacon/);
  assert.match(hook, /new SessionWatcher\(/);
});

test('the confirmation window starts on Cancel, never on the button that does it', () => {
  const dialog = code.find((c) => c.p.endsWith(join('ui', 'Dialog.tsx')))!.text;
  const buttons = jsxTags(dialog).filter((t) => t.name === 'button');
  const cancel = buttons.filter((b) => /\bref=\{cancelRef\}/.test(b.attrs));
  assert.equal(cancel.length, 1, 'one button holds cancelRef');
  assert.match(cancel[0]!.attrs, /onClick=\{onCancel\}/, 'cancelRef is the Cancel button');
  const yes = buttons.filter((b) => /data-testid="confirm-yes"/.test(b.attrs));
  assert.equal(yes.length, 1);
  assert.doesNotMatch(yes[0]!.attrs, /\bref=|autoFocus/, 'the confirm button takes no focus of its own');
  assert.doesNotMatch(dialog, /autoFocus/);
  // The one focus the window gives when it opens is Cancel's.
  const focusCalls = [...dialog.matchAll(/([\w.?]+)\.focus\(\)/g)].map((m) => m[1]);
  assert.equal(focusCalls[0], 'cancelRef.current?', 'the first focus goes to Cancel');
  for (const f of focusCalls.slice(1)) assert.doesNotMatch(f!, /confirm|yes|danger/i);
  for (const { p, text } of code) if (!p.endsWith('Dialog.tsx')) assert.doesNotMatch(text, /confirm-yes[^\n]*focus|autoFocus/, p);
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

test('the comment stripper keeps what stands inside a string, and the other-site check finds it', () => {
  const kept = stripComments(`const a = 'https://cdn.example.com/lib.js'; // https://docs.example.org/
const b = "//cdn.example.com/x.js"; /* https://c.example.org/ */`);
  assert.match(kept, /'https:\/\/cdn\.example\.com\/lib\.js'/, 'an address in single quotes is kept');
  assert.match(kept, /"\/\/cdn\.example\.com\/x\.js"/, 'a scheme-relative address in double quotes is kept');
  assert.doesNotMatch(kept, /docs\.example|c\.example/, 'comments are removed');
  assert.match(stripComments("const a = 'https://cdn.example.com/lib.js';"), OTHER_SITE);
  assert.match(stripComments('const t = `see //cdn.example.com/lib.js`;'), OTHER_SITE);
  assert.doesNotMatch(stripComments("const a = 1; // https://cdn.example.com/lib.js"), OTHER_SITE);
  assert.match(stripComments("const q = 'it\\'s'; const a = 'https://cdn.example.com/lib.js';"), OTHER_SITE, 'an escaped quote does not end the string');
});

test('the source names no other site', () => {
  for (const { p, text } of code) assert.doesNotMatch(text, OTHER_SITE, p);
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
