import { readFileSync } from 'node:fs';
import path from 'node:path';

import type { Plugin } from 'vite';
import { defineConfig } from 'vite';
import tsconfigPaths from 'vite-tsconfig-paths';

const SERVER_CONFIG_DIR = path.dirname(new URL(import.meta.url).pathname);
const rootTsconfig = path.resolve(SERVER_CONFIG_DIR, '../../tsconfig.json');

const rawMdPlugin: Plugin = {
  name: 'nuevos-vite-node-raw-md',
  load(id) {
    const [filepath] = id.split('?');
    if (!filepath.endsWith('.md')) return;

    return `export default ${JSON.stringify(readFileSync(filepath, 'utf8'))};`;
  },
};

export const honoServerPlugins = () => [
  rawMdPlugin,
  tsconfigPaths({ loose: true, projects: [rootTsconfig] }),
];

export const honoServerDedupe: string[] = [];

export default defineConfig({
  plugins: honoServerPlugins(),
  resolve: {
    dedupe: honoServerDedupe,
  },
});
