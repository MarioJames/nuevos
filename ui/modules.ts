import { mkdtempSync, readFileSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { basename, join, resolve, sep } from 'node:path';

import type { Plugin } from 'vite';

import { extra as extraDirs, PLUGINS_ROOT, read, ROOT, SHELL, types } from './declare.ts';

const TYPES = resolve(import.meta.dirname, 'src/types.gen.ts');
const SDK = resolve(import.meta.dirname, 'src/sdk.tsx');
const EXTRA = extraDirs();

/** The module whose ui/ directory holds this file, in this repository or in an extra directory. */
const owner = (file: string) => {
  if (file.startsWith(ROOT + sep)) return file.slice(ROOT.length + 1).split(sep)[0];
  if (file.startsWith(PLUGINS_ROOT + sep)) return file.slice(PLUGINS_ROOT.length + 1).split(sep)[0];
  for (const dir of EXTRA) if (file.startsWith(dir + sep)) return basename(dir);
  return undefined;
};
const inExtra = (file: string) => EXTRA.some((dir) => file.startsWith(dir + sep));
const s = JSON.stringify;

/**
 * Turns the declarations into code. NUEVOS_MODULES, set by cmd/pack, limits the
 * build: the code and texts of every other module stay out of it.
 */
export function modules(): Plugin {
  const only = process.env.NUEVOS_MODULES?.split(',');
  let d: ReturnType<typeof read>;
  let tempTypes = '';
  let tempDir = '';
  const packed = () =>
    d.modules.filter((m) => {
      if (m.name === SHELL) return true;
      if (m.firstPartyPlugin) return !only || only.includes('plugins');
      return !only || only.includes(m.name);
    });
  return {
    name: 'nuevos-modules',
    configResolved({ command, logger }) {
      d = read();
      if (d.problems.length) throw new Error(`\n${d.problems.join('\n')}\n`);
      for (const m of d.missing) logger.warn(m);
      const now = types(d);
      let have = '';
      try {
        have = readFileSync(TYPES, 'utf8');
      } catch {}
      if (have === now) {
        // types(d) is the types of this repository only, so a build with extra
        // modules compares against the same file. For that build alone, the
        // types including the extra modules go to a temporary file, and
        // src/sdk.tsx is pointed at it in resolveId below.
        if (EXTRA.length && command === 'build') {
          tempDir = mkdtempSync(join(tmpdir(), 'nuevos-types-'));
          tempTypes = join(tempDir, 'types.gen.ts');
          writeFileSync(tempTypes, types(d, true));
        }
        return;
      }
      if (command === 'build') throw new Error('ui/src/types.gen.ts is out of date: run bun ui/types.ts');
      writeFileSync(TYPES, now);
    },
    closeBundle() {
      if (tempDir) rmSync(tempDir, { force: true, recursive: true });
    },
    resolveId: {
      order: 'pre',
      async handler(source, importer) {
        // Colours of one deployment: cmd/pack -theme names a style sheet that is loaded last.
        if (source === 'virtual:theme.css' && process.env.NUEVOS_THEME) return process.env.NUEVOS_THEME;
        if (source.startsWith('virtual:')) return '\0' + source;
        if (tempTypes && importer === SDK && (source === './types.gen' || source.endsWith('/types.gen'))) return tempTypes;
        const from = importer && owner(importer);
        if (!from) return;
        // A file outside this repository has no node_modules near it: a bare
        // import is resolved as if src/sdk.tsx asked for it.
        const bare = !source.startsWith('.') && !source.startsWith('/');
        const target = importer && inExtra(importer) && bare ? await this.resolve(source, SDK, { skipSelf: true }) : await this.resolve(source, importer, { skipSelf: true });
        const to = target && owner(target.id);
        if (to && to !== from) this.error(`${from} must not import from module ${to}; use a <Slot> instead`);
        return target;
      },
    },
    load(id) {
      if (id === '\0virtual:theme.css') return '';
      if (id === '\0virtual:modules') {
        const icons = new Set<string>();
        const list = packed().map((m) => {
          const pages = m.pages.map(({ area, file, href, menu, needs, side, whole }) => {
            if (menu?.icon) icons.add(menu.icon);
            const entry = menu && `{ group: ${s(menu.group)}, icon: ${menu.icon}, order: ${menu.order ?? 99}, title: ${s(menu.title)} }`;
            return `{ area: ${s(area)}, href: ${s(href)}, menu: ${entry}, needs: ${s(needs)}, side: ${side && `lazy(() => import(${s(side)}))`}, view: lazy(() => import(${s(file)})), whole: ${s(whole)} }`;
          });
          const slots = m.slots.map(({ file, icon, into, match, needs, order, title }) => {
            if (icon) icons.add(icon);
            return `{ icon: ${icon}, into: ${s(into)}, match: ${s(match)}, module: ${s(m.name)}, needs: ${s(needs)}, order: ${order ?? 99}, title: ${s(title)}, view: lazy(() => import(${s(file)})) }`;
          });
          const entries = m.entries && `{ load: () => import(${s(m.entries.file)}), needs: ${s(m.entries.needs)} }`;
          return `{ entries: ${entries}, firstPartyPlugin: ${Boolean(m.firstPartyPlugin)}, name: ${s(m.name)}, pages: [${pages}], slots: [${slots}] }`;
        });
        return `import { lazy } from 'react';\nimport { ${[...icons]} } from 'lucide-react';\nexport const areas = ${s(d.areas)};\nexport default [${list.join(',\n')}];`;
      }
      if (id === '\0virtual:locales') return `export default { ${d.languages.map((l) => `${s(l)}: () => import(${s(`virtual:locale/${l}`)})`)} };`;
      // One file per language, with the texts of all packed modules.
      const language = id.split('\0virtual:locale/')[1];
      if (language) return `export default ${s(Object.fromEntries(packed().map((m) => [m.name, m.locales[language] ?? {}])))};`;
    },
  };
}
