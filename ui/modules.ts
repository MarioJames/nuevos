import { readFileSync, writeFileSync } from 'node:fs';
import { resolve, sep } from 'node:path';

import type { Plugin } from 'vite';

import { read, ROOT, SHELL, types } from './declare.ts';

const TYPES = resolve(import.meta.dirname, 'src/types.gen.ts');

/** The module whose ui/ directory holds this file. */
const owner = (file: string) => (file.startsWith(ROOT + sep) ? file.slice(ROOT.length + 1).split(sep)[0] : undefined);
const s = JSON.stringify;

/**
 * Turns the declarations into code. NUEVOS_MODULES, set by cmd/pack, limits the
 * build: the code and texts of every other module stay out of it.
 */
export function modules(): Plugin {
  const only = process.env.NUEVOS_MODULES?.split(',');
  let d: ReturnType<typeof read>;
  const packed = () => d.modules.filter((m) => m.name === SHELL || !only || only.includes(m.name));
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
      if (have === now) return;
      if (command === 'build') throw new Error('ui/src/types.gen.ts is out of date: run bun ui/types.ts');
      writeFileSync(TYPES, now);
    },
    resolveId: {
      order: 'pre',
      async handler(source, importer) {
        // Colours of one deployment: cmd/pack -theme names a style sheet that is loaded last.
        if (source === 'virtual:theme.css' && process.env.NUEVOS_THEME) return process.env.NUEVOS_THEME;
        if (source.startsWith('virtual:')) return '\0' + source;
        const from = importer && owner(importer);
        if (!from) return;
        const target = await this.resolve(source, importer, { skipSelf: true });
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
          return `{ entries: ${entries}, name: ${s(m.name)}, pages: [${pages}], slots: [${slots}] }`;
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
