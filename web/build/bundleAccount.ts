import { mkdirSync, writeFileSync } from 'node:fs';
import { dirname, isAbsolute, relative, resolve, sep } from 'node:path';

import type { Plugin } from 'vite';

/**
 * The bundle's account: the id of every module the bundler put into an
 * output chunk, so that the release's third-party notices list the packages
 * the screens really contain (release-tool notices reads it).
 *
 * The ids come from the bundler itself: in the generateBundle hook each
 * output chunk's `modules` holds "information about the modules included in
 * this chunk", keyed by module id (the bundler's OutputChunk type, in its
 * own type definitions). A module with a file behind it has its path as id;
 * one the bundler or a plugin made has an id that starts with a NUL byte,
 * like the bundler's runtime helper, "\0" followed by the bundler's package
 * name and a file name (its RUNTIME_MODULE_ID, in the same type
 * definitions). Paths are written relative to the screens' folder
 * with "/" separators, any query kept; a made id is kept as it is, the path
 * after its NUL made relative the same way when it is one.
 *
 * Nothing is written unless a file is named: the release build names one
 * (CDM_BUNDLE_ACCOUNT, release/build.sh); a build on a developer's computer
 * leaves no file behind.
 */
export function bundleAccount(file: string | undefined): Plugin {
  let root = process.cwd();
  return {
    name: 'cdm-bundle-account',
    apply: 'build',
    configResolved(config) {
      root = config.root;
    },
    generateBundle(_options, bundle) {
      if (!file) return;
      const ids = new Set<string>();
      for (const output of Object.values(bundle)) {
        if (output.type !== 'chunk') continue;
        for (const id of Object.keys(output.modules)) ids.add(accountId(root, id));
      }
      const modules = [...ids].sort((a, b) => (a < b ? -1 : a > b ? 1 : 0));
      mkdirSync(dirname(resolve(file)), { recursive: true });
      writeFileSync(resolve(file), `${JSON.stringify({ modules }, null, 1)}\n`);
    },
  };
}

/** A module's id as the account writes it (see bundleAccount). */
export function accountId(root: string, id: string): string {
  const made = id.startsWith('\0');
  const body = made ? id.slice(1) : id;
  const q = body.indexOf('?');
  const file = q < 0 ? body : body.slice(0, q);
  const query = q < 0 ? '' : body.slice(q);
  if (!isAbsolute(file)) return id;
  const rel = relative(root, file).split(sep).join('/');
  return (made ? '\0' : '') + rel + query;
}
