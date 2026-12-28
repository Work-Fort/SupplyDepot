// SPDX-License-Identifier: Apache-2.0
import { federation } from '@module-federation/vite';
import solid from '@solidjs/vite-plugin';
import { defineConfig } from 'vite';

// `pnpm dev` sends the API's requests to a running Supply Depot.
const depot = process.env.SUPPLY_DEPOT_URL ?? 'http://127.0.0.1:17300';

export default defineConfig({
  plugins: [
    solid(),
    federation({
      name: 'supply_depot',
      filename: 'remoteEntry.js',
      exposes: { './index': './src/index.tsx' },
      // Scope shares its copy of the components. Solid isn't shared: each
      // remote brings its own.
      shared: { '@voidable/ui': { singleton: true } },
      dts: false,
    }),
  ],
  server: { proxy: { '/v1': { target: depot, changeOrigin: true } } },
  // The files are served under /ui/, and by Scope's proxy under another path.
  base: './',
  build: { target: 'esnext', outDir: 'dist', emptyOutDir: true },
});
