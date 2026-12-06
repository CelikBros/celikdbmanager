import assert from 'node:assert/strict';
import { mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { dirname, join } from 'node:path';
import { pathToFileURL } from 'node:url';
import { test } from 'node:test';

import { build, type Plugin } from 'vite';

import { accountId, bundleAccount } from './bundleAccount.ts';

// The account is the bundler's own list of the modules it put into the
// output: a package the screens import is in it, as soon as they import it;
// a package only the build runs is not; the screens' own modules are, as
// paths of the screens' folder.

function put(file: string, text: string): void {
  mkdirSync(dirname(file), { recursive: true });
  writeFileSync(file, text);
}

function pkg(root: string, name: string, main: string): void {
  const dir = join(root, 'node_modules', ...name.split('/'));
  put(join(dir, 'package.json'), JSON.stringify({ name, version: '1.0.0', license: 'MIT', type: 'module', main: 'index.js' }));
  put(join(dir, 'index.js'), main);
}

async function account(root: string, main: string, plugins: Plugin[]): Promise<string[]> {
  put(join(root, 'main.js'), main);
  const file = join(root, 'out', 'account.json');
  rmSync(file, { force: true });
  await build({
    root,
    configFile: false,
    logLevel: 'silent',
    plugins: [...plugins, bundleAccount(file)],
    // As the screens' own build: no preload helper.
    build: { outDir: join(root, 'dist'), emptyOutDir: true, minify: false, modulePreload: { polyfill: false } },
  });
  return (JSON.parse(readFileSync(file, 'utf8')) as { modules: string[] }).modules;
}

test('a bundled package is in the account as soon as the screens use it, a build tool never', async () => {
  const root = mkdtempSync(join(tmpdir(), 'cdm-account-'));
  try {
    put(join(root, 'index.html'), '<!doctype html><script type="module" src="/main.js"></script>');
    put(join(root, 'own.js'), 'export const own = "own";\n');
    pkg(root, 'fakelib', 'export const hello = "hello";\n');
    pkg(root, '@scope/scoped', 'export const scoped = "scoped";\n');
    pkg(root, 'newlib', 'export const added = "added";\n');
    pkg(root, 'faketool', 'export const shout = (s) => s.toUpperCase();\n');
    // A package of one constant, which the bundler inlines where it is used.
    pkg(root, 'constlib', 'export const K = "constant";\n');
    // A plugin that runs a package at build time: the package does its work
    // in the build and puts no module into the bundle.
    const tool = (await import(pathToFileURL(join(root, 'node_modules', 'faketool', 'index.js')).href)) as {
      shout: (s: string) => string;
    };
    const buildTool: Plugin = {
      name: 'uses-a-build-tool',
      transform(code, id) {
        return id.endsWith('own.js') ? code.replace('"own"', JSON.stringify(tool.shout('own'))) : null;
      },
    };

    const before = await account(
      root,
      'import { hello } from "fakelib";\nimport { scoped } from "@scope/scoped";\nimport { K } from "constlib";\nimport { own } from "./own.js";\ndocument.title = hello + scoped + K + own;\n',
      [buildTool],
    );
    assert.ok(before.includes('node_modules/fakelib/index.js'), before.join('\n'));
    assert.ok(before.includes('node_modules/@scope/scoped/index.js'), before.join('\n'));
    assert.ok(before.includes('node_modules/constlib/index.js'), before.join('\n'));
    assert.ok(before.includes('main.js') && before.includes('index.html'), before.join('\n'));
    assert.ok(!before.some((id) => id.includes('faketool')), 'a build tool is in the account');
    assert.ok(!before.some((id) => id.includes('newlib')), 'a package not imported is in the account');
    assert.ok(before.every((id) => !id.includes(root) && !id.includes('\\')), 'an id is not relative');

    // The screens start to use one more package: it is in the account.
    const after = await account(
      root,
      'import { hello } from "fakelib";\nimport { added } from "newlib";\ndocument.title = hello + added;\n',
      [buildTool],
    );
    assert.ok(after.includes('node_modules/newlib/index.js'), after.join('\n'));
    assert.ok(!after.some((id) => id.includes('@scope/scoped')), 'a package no longer imported is in the account');
  } finally {
    rmSync(root, { recursive: true, force: true });
  }
});

test('no file is named, nothing is written', async () => {
  const plugin = bundleAccount(undefined);
  const hook = plugin.generateBundle as unknown as (o: unknown, b: unknown) => void;
  assert.doesNotThrow(() => hook.call({}, {}, { 'a.js': { type: 'chunk', modules: { x: {} } } }));
});

test('ids are written relative to the screens folder, made ones keep their mark', () => {
  const root = join(tmpdir(), 'screens');
  assert.equal(accountId(root, join(root, 'node_modules', 'a', 'b.js')), 'node_modules/a/b.js');
  assert.equal(accountId(root, `${join(root, 'src', 'c.ts')}?x=1`), 'src/c.ts?x=1');
  assert.equal(accountId(root, '\0bundler/runtime.js'), '\0bundler/runtime.js');
  assert.equal(accountId(root, `\0${join(root, 'node_modules', 'd', 'e.js')}?proxy`), '\0node_modules/d/e.js?proxy');
  assert.equal(accountId(root, join(root, '..', 'outside.js')), '../outside.js');
});
