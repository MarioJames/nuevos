import react from '@vitejs/plugin-react';
import { resolve } from 'node:path';
import { defineConfig } from 'vite';

import { modules } from './modules.ts';

export default defineConfig({
  plugins: [modules(), react()],
  resolve: { alias: { '@nuevos/ui': resolve(import.meta.dirname, 'src/sdk.tsx') } },
  server: { fs: { allow: ['..'] } },
});
