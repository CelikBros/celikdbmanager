import { writeFileSync } from 'node:fs';
import { fileURLToPath } from 'node:url';

import react from '@vitejs/plugin-react';
import { defineConfig, type Plugin } from 'vite';

import { bundleAccount } from './build/bundleAccount.ts';

// The screens are built into internal/webui/dist, which the program embeds
// (internal/webui/webui.go). The folder's placeholder .gitkeep is tracked by
// git; the build empties the folder and puts the placeholder back.
const outDir = fileURLToPath(new URL('../internal/webui/dist', import.meta.url));

const keepPlaceholder: Plugin = {
  name: 'cdm-keep-placeholder',
  apply: 'build',
  closeBundle() {
    writeFileSync(`${outDir}/.gitkeep`, '');
  },
};

export default defineConfig({
  // The release build names a file for the bundle's account
  // (build/bundleAccount.ts); other builds write none.
  plugins: [react(), keepPlaceholder, bundleAccount(process.env.CDM_BUNDLE_ACCOUNT)],
  base: '/',
  build: {
    outDir,
    emptyOutDir: true,
    // Everything is a file the program serves: no data: addresses, no
    // inline script (the Content-Security-Policy allows neither inline
    // script nor inline style).
    assetsInlineLimit: 0,
    modulePreload: { polyfill: false },
    sourcemap: false,
    target: 'es2023',
  },
});
