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

/**
 * An address of another site: with a scheme (also a scheme alone, as an
 * address joined from strings begins), scheme-relative with a host, or a
 * scheme-relative "//" that a string ends with, so that a host is joined to it.
 */
const OTHER_SITE = /https?:\/\/|\/\/[a-z0-9-]+(?:\.[a-z0-9-]+)*\.[a-z]{2,}\/|(['"`])\/\/\1|`\/\/\$\{/i;

/**
 * The panel way's two addresses, both the door's fixed ones (lib/door.ts):
 * the link back, in ui/PanelBack.tsx, only as href={DOOR_BACK}; and the door's
 * page for a window that is over, only through goToDoorPage in lib/door.ts.
 */
const PANEL_BACK = join('ui', 'PanelBack.tsx');
const isPanelBack = (p: string) => p.endsWith(PANEL_BACK);
const DOOR = join('lib', 'door.ts');
const isDoor = (p: string) => p.endsWith(DOOR);
/** The one link whose address is set from code: an object URL of a fetched file (lib/save.ts). */
const SAVE = join('lib', 'save.ts');
const isSave = (p: string) => p.endsWith(SAVE);

test('nothing from a database is read as markup, address or code', () => {
  for (const { p, text } of code) {
    assert.doesNotMatch(text, /dangerouslySetInnerHTML|\.innerHTML|\.outerHTML|insertAdjacentHTML|document\.write/, p);
    assert.doesNotMatch(text, /\beval\s*\(|new Function\s*\(|setTimeout\(\s*['"`]/, p);
    let checked = isPanelBack(p) ? text.replace('href={DOOR_BACK}', '') : text;
    if (isDoor(p)) checked = checked.replace('window.location.assign(to);', '');
    assert.doesNotMatch(checked, /\bhref=\{|\bsrc=\{|window\.open\(|location\.(href|assign|replace)/, `${p}: an address made from data`);
  }
});

test('the panel way goes only to the door\'s fixed addresses', () => {
  const back = code.find((c) => isPanelBack(c.p))!.text;
  assert.equal(back.match(/\bhref=\{/g)?.length, 1, 'one href from an expression');
  assert.match(back, /href=\{DOOR_BACK\}/);
  assert.match(back, /import \{ DOOR_BACK \} from '\.\.\/lib\/door\.ts'/);
  assert.doesNotMatch(back, /\btarget=|window\.open|rel=\{/, 'an ordinary link in the same window');
  const door = code.find((c) => isDoor(c.p))!.text;
  assert.match(door, /export const DOOR_BACK = '\/\.celikpanel\/back';/);
  assert.match(door, /export const DOOR_ENDED = '\/\.celikpanel\/ended';/);
  const go = door.slice(door.indexOf('export function goToDoorPage'));
  const guard = 'if (!isEndedAddress(to) && to !== DOOR_BACK) return;';
  assert.ok(go.indexOf(guard) >= 0 && go.indexOf(guard) < go.indexOf('window.location.assign(to);'), 'the address is checked before it is used');
  assert.equal(door.match(/location\.assign/g)?.length, 1);
});

test('the window\'s start code and key are held by one module and leave it only as request headers and the end beacon\'s form', () => {
  const own = code.find((c) => c.p.endsWith(join('lib', 'windowKey.ts')))!.text;
  assert.doesNotMatch(own, /Storage|console\.|document\.|fetch\(|XMLHttpRequest|sendBeacon/);
  assert.match(own, /let key: string \| null = null;/);
  assert.match(own, /let start: string \| null = null;/);
  assert.match(own, /return \{ \[WINDOW_HEADER\]: key \};/);
  assert.match(own, /return start === null \? \{\} : \{ \[START_HEADER\]: start \};/);
  assert.equal(own.match(/new URLSearchParams\(\{ k: key \}\)/g)?.length, 1, 'the beacon\'s form, once');
  assert.match(own, /replace\(withoutFragment\(place\.href\)\)/, 'the fragment leaves the address');
  for (const { p, text } of code) {
    if (p.endsWith(join('lib', 'windowKey.ts'))) continue;
    assert.doesNotMatch(text, /X-CDM-Window|X-CDM-Start|location\.hash|\.hash\b/i, `${p} reads the key, the code or the fragment`);
  }
  // The one beacon: in src/boot.ts, through the module's own endBeacon.
  for (const { p, text } of code) {
    const n = text.match(/sendBeacon/g)?.length ?? 0;
    if (p.endsWith('boot.ts')) assert.equal(n, 1, p);
    else assert.equal(n, 0, `${p} sends a beacon`);
  }
  const boot = code.find((c) => c.p.endsWith('boot.ts'))!.text;
  assert.match(boot, /endBeacon\(\(address, body\) => navigator\.sendBeacon\(address, body\)\)/);
  assert.match(
    boot,
    /if \(restoredFromCache\(event\.persisted, \(\) => void new Client\(\)\.raw\('POST', END_ROUTE, \{ noBody: true, keepalive: true \}\)\)\) goToDoorPage\(DOOR_ENDED\);/,
    'a page brought back from the back/forward cache ends a window it still holds, then leaves',
  );
  assert.match(boot, /window\.addEventListener\('hashchange', \(\) => startArrivedInBrowser\(\)\);/, 'a start code arriving later leaves the address');
  // The code leaves the address first of all: the first statement of src/boot.ts.
  const first = stripComments(boot).split('\n').map((l) => l.trim()).filter((l) => l !== '' && !l.startsWith('import '));
  assert.equal(first[0], 'takeStartFromBrowser();', 'the boot takes the start code before anything else');
  // It runs first: src/main.tsx imports src/boot.ts before anything else.
  const main = readFileSync(join(src, 'main.tsx'), 'utf8');
  assert.match(stripComments(main).trimStart(), /^import '\.\/boot\.ts';/);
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
      // expression; a literal like href="#main" is the page's own. The one
      // exception is the link back to the panel (PANEL_BACK, checked above).
      if (/^[a-z]/.test(tag.name)) {
        const allowed = isPanelBack(p) && tag.name === 'a' && /\bhref=\{DOOR_BACK\}/.test(tag.attrs) ? ['href'] : [];
        for (const n of named) assert.ok(!ADDRESS_OR_STYLE.has(n) || allowed.includes(n), `${p}: <${tag.name} ${n}={...}> takes a style or an address from a value`);
        assert.doesNotMatch(tag.attrs, /\bstyle\s*=/, `${p}: <${tag.name} style=...>`);
      }
    }
    assert.doesNotMatch(text, /\.style\b|\bcssText\b|setProperty\(|insertRule\(|adoptedStyleSheets|new CSSStyleSheet/, `${p}: a style set from code`);
    assert.doesNotMatch(text, /setAttribute(NS)?\(\s*['"`](href|src|srcset|srcdoc|action|formaction|style|on\w+|xlink:href|data|poster|ping)['"`]/i, `${p}: an address, a style or a handler set from code`);
    // The one exception: lib/save.ts points its hidden link at the bytes the
    // page fetched (an object URL), checked below.
    const own = isSave(p) ? text.replace('link.href = url;', '') : text;
    assert.doesNotMatch(own, /\.(href|src|srcset|srcdoc|action|formAction|poster)\s*=[^=]/, `${p}: an address set from code`);
    assert.doesNotMatch(text, /\bcreateElement\s*\(|\bcloneElement\s*\(/, `${p}: an element made from code`);
  }
});

test('the one address set from code is an object URL of bytes the page fetched itself', () => {
  const save = code.find((c) => isSave(c.p))!.text;
  assert.equal(save.match(/\.href\s*=[^=]/g)?.length, 1, 'one address set');
  const made = save.indexOf('const url = urls.createObjectURL(blob);');
  const set = save.indexOf('link.href = url;');
  assert.ok(made >= 0 && set > made, 'the address is the object URL made just before');
  assert.equal(save.match(/\burl\s*=[^=]/g)?.length, 1, 'url is never given another value');
  assert.match(save, /urls\.revokeObjectURL\(url\)/, 'the address is given back');
  // Only the file of a job is saved so: saveBlob takes a Blob, and only
  // lib/save.ts (saveExport, for screens/Transfer.tsx) calls it.
  assert.match(save, /export function saveBlob\(link: HTMLAnchorElement, blob: Blob, name: string,/);
  for (const { p, text } of code) {
    if (isSave(p) || p.endsWith(join('screens', 'Transfer.tsx'))) continue;
    assert.doesNotMatch(text, /saveBlob|createObjectURL/, `${p} makes an address of bytes`);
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
  const door = code.find((c) => c.p.endsWith(join('app', 'doorWatch.ts')))!.text;
  assert.doesNotMatch(door, /setTimeout|setInterval|requestAnimationFrame|\.post\(|\.get\(|fetch\(|sendBeacon|\/api\/v1\/presence/);
  assert.match(door, /new DoorClock\(/);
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
  assert.match("const a = 'https://x';", OTHER_SITE);
  assert.match('const t = `https://${host}/`;', OTHER_SITE, 'an address built in a template is found');
  // Addresses joined from strings.
  assert.match(stripComments("fetch('https://' + host + '/x.js')"), OTHER_SITE);
  assert.match(stripComments('const u = "http://" + cdn;'), OTHER_SITE);
  assert.match(stripComments("new URL('//' + host)"), OTHER_SITE);
  assert.match(stripComments('new URL(`//${host}/x.js`)'), OTHER_SITE);
  // The page's own paths are not taken for one.
  assert.doesNotMatch(stripComments("const a = '/api/v1/state'; const b = '/.celikpanel/ended';"), OTHER_SITE);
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
