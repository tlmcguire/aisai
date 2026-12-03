import { readFileSync } from 'node:fs';

import { defineConfig } from 'vitest/config';

const pkg = JSON.parse(readFileSync(new URL('./package.json', import.meta.url), 'utf8')) as { version: string };

/**
 * Renderer build only. The Tauri host (src-tauri) serves the output.
 */
export default defineConfig({
  root: '.',
  // Relative base so the built bundle can be loaded over file:// in production.
  base: './',
  define: { __APP_VERSION__: JSON.stringify(pkg.version) },
  build: {
    outDir: 'dist/renderer',
    emptyOutDir: true,
    target: ['chrome128', 'safari16.4'],
    sourcemap: true,
    chunkSizeWarningLimit: 1500,
  },
  server: {
    port: 5273,
    strictPort: true,
  },
  test: {
    environment: 'node',
    include: ['test/**/*.test.ts'],
  },
});
