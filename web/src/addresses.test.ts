import assert from 'node:assert/strict';
import { existsSync, readdirSync, readFileSync, statSync } from 'node:fs';
import { join, relative, sep } from 'node:path';
import { fileURLToPath } from 'node:url';
import { test } from 'node:test';

// Every address the built page can ask for. Behind the panel's door a
// same-origin request with a live key to a path the door does not serve is
// answered 404 and ENDS the window; a service worker's fetch is refused. So
// the page asks only for its embedded files, for /api/v1/... and for the
// door's own routes; never for anything else under /api/ or /.celikpanel/,
// never for a source map, and its icon is one of its files. These checks read
// the built screens (internal/webui/dist) and list what they find; the
// browser test of the panel way (web/e2e/panel.spec.ts) watches every request
// a whole run makes and counts the door's 404s.

const root = fileURLToPath(new URL('..', import.meta.url));
const src = join(root, 'src');
const dist = join(root, '..', 'internal', 'webui', 'dist');
const built = existsSync(join(dist, 'index.html'));

function files(dir: string, ext: RegExp): string[] {
  if (!existsSync(dir)) return [];
  return readdirSync(dir).flatMap((name) => {
    const p = join(dir, name);
    if (statSync(p).isDirectory()) return files(p, ext);
    return ext.test(p) ? [p] : [];
  });
}

/** The door's routes the page may ask for (and the prefix its key check names). */
const DOOR_ROUTES = ['/.celikpanel/', '/.celikpanel/start', '/.celikpanel/end', '/.celikpanel/state', '/.celikpanel/activity', '/.celikpanel/back', '/.celikpanel/ended'];

/** The program's routes the page names whole, from its root; the rest are joined to a connection's path. */
const API_ROOTS = [
  '/api/v1/',
  '/api/v1/state',
  '/api/v1/setup',
  '/api/v1/sign-in',
  '/api/v1/sign-out',
  '/api/v1/presence',
  '/api/v1/drivers',
  '/api/v1/texts/',
  '/api/v1/connections',
  '/api/v1/connections/',
  '/api/v1/connections/test',
  // The jobs of export and import (lib/transfer.ts): asked for in the stand-alone way only.
  '/api/v1/transfers',
  '/api/v1/transfers/',
  '/api/v1/transfers/forms',
];

/**
 * The parts joined after a connection's or a console's path
 * (connectionPath, consolePath in lib/api.ts), so under /api/v1/connections/,
 * or after a job's path (jobPath in lib/transfer.ts), so under /api/v1/transfers/.
 */
const API_PARTS = [
  '/',
  '/list',
  '/describe',
  '/section',
  '/outline',
  '/facts',
  '/kinds',
  '/count',
  '/read',
  '/open',
  '/close',
  '/run',
  '/stop',
  '/consoles',
  '/consoles/',
  '/activity',
  '/activity/stop',
  '/tables/run',
  '/tables/plan',
  '/tables/form',
  '/tables/describe',
  '/changes/run',
  '/changes/plan',
  '/exports',
  '/imports',
  '/file',
  '/cancel',
];

/** The string literals of a bundle that begin with "/": the paths it can name. */
function pathLiterals(text: string): string[] {
  return [...new Set([...text.matchAll(/["'`](\/[A-Za-z0-9._~%/-]*)/g)].map((m) => m[1]!))].sort();
}

test('the built page asks for its own files only, and its icon is one of them', { skip: !built && 'not built' }, () => {
  const html = readFileSync(join(dist, 'index.html'), 'utf8');
  const asked = [...html.matchAll(/\s(?:src|href)="([^"]*)"/g)].map((m) => m[1]!);
  assert.ok(asked.length >= 4, asked.join(' '));
  for (const a of asked) {
    assert.match(a, /^\/[A-Za-z0-9._/-]+$/, `${a}: a path of the page's own origin`);
    assert.ok(existsSync(join(dist, ...a.slice(1).split('/'))), `${a}: an embedded file`);
  }
  assert.match(html, /<link rel="icon" href="\/favicon\.svg"/, 'the icon is named, so the browser asks for no other');
  assert.ok(existsSync(join(dist, 'favicon.svg')));
  const embedded = files(dist, /./).map((p) => `/${relative(dist, p).split(sep).join('/')}`);
  for (const p of files(dist, /\.(html|js|css|svg)$/)) {
    const text = readFileSync(p, 'utf8');
    assert.doesNotMatch(text, /sourceMappingURL|sourceURL=/, `${p}: a source map the browser would ask for`);
    assert.doesNotMatch(text, /serviceWorker|importScripts|new (Shared)?Worker\(|EventSource|WebSocket/, `${p}: a service worker, a worker or a stream`);
  }
  for (const p of files(dist, /\.css$/)) {
    for (const m of readFileSync(p, 'utf8').matchAll(/url\(\s*["']?([^"')]*)/g)) {
      assert.ok(m[1]!.startsWith('data:') || embedded.includes(m[1]!), `${p}: url(${m[1]})`);
    }
  }
});

test('every address the built page can name is a door\'s route, the program\'s /api/v1/, or a part joined to a connection\'s path', { skip: !built && 'not built' }, (t) => {
  const named = files(join(dist, 'assets'), /\.js$/).flatMap((p) => pathLiterals(readFileSync(p, 'utf8')));
  const door = [...new Set(named.filter((a) => a.startsWith('/.celikpanel')))].sort();
  const api = [...new Set(named.filter((a) => a.startsWith('/api')))].sort();
  const parts = [...new Set(named.filter((a) => !a.startsWith('/.celikpanel') && !a.startsWith('/api')))].sort();
  t.diagnostic(`the door's routes: ${door.join(' ')}`);
  t.diagnostic(`the program's routes: ${api.join(' ')}`);
  t.diagnostic(`parts joined to a connection's path: ${parts.join(' ')}`);
  for (const a of door) assert.ok(DOOR_ROUTES.includes(a), `${a}: a path under /.celikpanel/ the door does not serve`);
  for (const a of api) {
    assert.ok(a.startsWith('/api/v1/'), `${a}: under /api/ but outside /api/v1/`);
    assert.ok(API_ROOTS.includes(a), `${a}: a route of the program this list does not know`);
  }
  for (const a of parts) assert.ok(API_PARTS.includes(a), `${a}: a path that is neither the door's nor the program's`);
  assert.ok(door.includes('/.celikpanel/start') && door.includes('/.celikpanel/end'), 'the start and the end are named');
});

test('only the client fetches, no worker, and presence only in the stand-alone way', () => {
  const code = files(src, /\.(ts|tsx)$/)
    .filter((p) => !p.endsWith('.test.ts'))
    .map((p) => ({ p, text: readFileSync(p, 'utf8') }));
  for (const { p, text } of code) {
    // A fetch goes only through the client (lib/api.ts); the end beacon only from src/boot.ts.
    if (!p.endsWith(join('lib', 'api.ts'))) assert.doesNotMatch(text, /\bfetch\(/, `${p} fetches by itself`);
    assert.doesNotMatch(text, /navigator\.serviceWorker|importScripts|new (Shared)?Worker\(|EventSource|WebSocket/, `${p}: a service worker, a worker or a stream`);
  }
  // The same lists hold for the source, so a new address fails here before
  // any build: every literal under /api/ or /.celikpanel/ is one of them.
  for (const { p, text } of code) {
    for (const a of pathLiterals(text)) {
      if (a.startsWith('/.celikpanel')) assert.ok(DOOR_ROUTES.includes(a), `${p}: ${a} is a path under /.celikpanel/ the door does not serve`);
      else if (a.startsWith('/api')) assert.ok(API_ROOTS.includes(a), `${p}: ${a} is not one of the program's routes under /api/v1/`);
    }
  }
  // The parts are joined only after a connection's or a console's path.
  const api = code.find(({ p }) => p.endsWith(join('lib', 'api.ts')))!.text;
  assert.match(api, /return `\/api\/v1\/connections\/\$\{encodeURIComponent\(id\)\}\$\{rest\}`;/);
  assert.match(api, /return connectionPath\(connId, `\/consoles\/\$\{encodeURIComponent\(consoleId\)\}\$\{rest\}`\);/);
  const presence = code.filter(({ text }) => text.includes('/api/v1/presence')).map(({ p }) => relative(src, p).split(sep).join('/'));
  assert.deepEqual(presence, ['lib/watch.ts'], 'the presence route is named in the stand-alone watch alone');
  const app = code.find(({ p }) => p.endsWith(join('app', 'App.tsx')))!.text;
  assert.match(app, /useSessionWatch\(client, phase === 'app' && way === 'standalone'/, 'the stand-alone watch runs only in the stand-alone way');
});
