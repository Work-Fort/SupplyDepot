// SPDX-License-Identifier: Apache-2.0
import solid from '@solidjs/vite-plugin';
import { defineConfig } from 'vitest/config';

export default defineConfig({
  plugins: [solid()],
  test: {
    environment: 'jsdom',
    include: ['test/**/*.test.{ts,tsx}'],
    // Any use of browser storage fails the test.
    setupFiles: ['test/storage.ts'],
    // Without it, the tests would get app.css empty.
    css: true,
    // Real custom elements in jsdom are slow on a busy CI runner with 2 cores.
    testTimeout: 20_000,
  },
});
