import path from 'node:path';
import { defineConfig } from 'vitest/config';

export default defineConfig({
  resolve: {
    alias: {
      '@/config': path.resolve(__dirname, './packages/database/src/config'),
      '@/const': path.resolve(__dirname, './packages/const/src'),
      '@/database': path.resolve(__dirname, './packages/database/src'),
      '@/envs': path.resolve(__dirname, './packages/env/src'),
      '@/libs': path.resolve(__dirname, './apps/server/src/libs'),
      '@/server': path.resolve(__dirname, './apps/server/src'),
      '@/types': path.resolve(__dirname, './packages/types/src'),
      '@/utils': path.resolve(__dirname, './packages/utils/src'),
    },
  },
  test: {
    environment: 'node',
    globals: true,
    globalSetup: ['./packages/database/tests/pgliteSnapshot.globalSetup.ts'],
    include: ['packages/**/src/**/*.test.ts', 'apps/server/src/**/*.test.ts'],
  },
});
