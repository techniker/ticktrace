import { svelte } from '@sveltejs/vite-plugin-svelte';
import { defineConfig } from 'vitest/config';
import { thirdPartyLicences } from './scripts/licences.mjs';

// The build goes into internal/web/dist/app, which the Go binary embeds. It is
// git-ignored; the tracked placeholder internal/web/dist/index.html is never
// touched.
export default defineConfig({
  // thirdPartyLicences: the licence texts of the bundled npm packages go
  // into the build (assets/licences/, see THIRD_PARTY.md).
  plugins: [svelte(), thirdPartyLicences()],
  build: {
    outDir: '../internal/web/dist/app',
    emptyOutDir: true,
    assetsInlineLimit: 0, // the font stays a file under /assets/
  },
  server: {
    proxy: {
      '/api': { target: 'http://127.0.0.1:8080', ws: true },
    },
  },
  test: {
    include: ['src/**/*.test.ts'],
    // The palette test reads theme.css (?raw); other CSS stays stubbed.
    css: { include: [/theme\.css/] },
  },
});
