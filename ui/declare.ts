// Reads what modules declare, ui/ui.json and ui/locales/*.json, and checks it
// before anything runs.
import { existsSync, readdirSync, readFileSync } from 'node:fs';
import { basename, resolve } from 'node:path';

import * as icons from 'lucide-react';

export const ROOT = resolve(import.meta.dirname, '../modules');
/** Directories of first-party plugins shipped by this repository, each with an optional ui/ui.json. */
export const PLUGINS_ROOT = resolve(import.meta.dirname, '../plugins');
/** Directories of modules outside this repository, comma-separated in NUEVOS_EXTRA (set by cmd/pack). */
export const extra = () => (process.env.NUEVOS_EXTRA ?? '').split(',').filter(Boolean).map((d) => resolve(d));
/** The shell declares its own pages and texts in the same way. */
export const SHELL = 'system';
export const DEFAULT = 'zh-CN';

interface Page {
  area?: string;
  menu?: { group?: string; icon?: string; order?: number; title: string };
  needs?: string;
  path?: string;
  /** Replaces the sidebar while the page is open, such as the topics of one agent. */
  side?: string;
  view: string;
  /** Uses the whole card, without the padding of a table or a form. */
  whole?: boolean;
}
/**
 * How a slot shows what it gets. actions: a row of buttons. panels: one at a
 * time, with a title and an icon. sections: one below the other, with a title.
 * match: the one piece that is there for a type, such as a tool.
 */
const SHAPES = ['actions', 'panels', 'sections', 'match'];
interface Opening {
  /** Only a first-party plugin under plugins/<name>/ui may fill this slot. */
  firstPartyOnly?: boolean;
  props: Record<string, 'boolean' | 'number' | 'string'>;
  shape: string;
}
interface Piece {
  icon?: string;
  into: string;
  match?: string;
  needs?: string;
  order?: number;
  title?: string;
  view: string;
}
interface Declared {
  /** A file whose default export finds menu entries at run time. */
  entries?: { from: string; needs?: string };
  opens?: Record<string, Opening>;
  pages?: Page[];
  slots?: Piece[];
}
type Texts = Record<string, string>;
export interface Module {
  dir: string;
  /** Of a module outside this repository. */
  extra?: boolean;
  /** Of a plugin under plugins/<name>/ui. */
  firstPartyPlugin?: boolean;
  entries?: { file: string; needs?: string };
  locales: Record<string, Texts>;
  name: string;
  opens: Record<string, Opening>;
  pages: { area: string; file: string; href: string; menu?: Page['menu']; needs?: string; side?: string; whole?: boolean }[];
  slots: (Piece & { file: string })[];
}

const json = (file: string) => {
  try {
    return JSON.parse(readFileSync(file, 'utf8'));
  } catch (e) {
    throw new Error(`${file}: ${(e as Error).message}`);
  }
};
/** Languages differ in their plural forms, so `files_one` and `files_other` count as `files`. */
const base = (key: string) => key.replace(/_(zero|one|two|few|many|other)$/, '');
const holes = (text: string) => [...text.matchAll(/\{\{(\w+)/g)].map((m) => m[1]).filter((n) => n !== 'count').sort().join();

export function read(modulesDir = ROOT, dirs: string[] = extra(), pluginsDir = PLUGINS_ROOT) {
  const problems: string[] = [];
  const missing: string[] = [];
  const areas: Record<string, { groups: string[]; path: string }> = json(resolve(import.meta.dirname, 'areas.json'));
  const operations = Object.values(json(resolve(import.meta.dirname, '../openapi.json')).paths).flatMap((p) => Object.values(p as object));
  const permissions = [...new Set(operations.map((o) => o['x-permission']).filter(Boolean))].sort() as string[];
  // The operations of an extra module are not in openapi.json of this repository.
  // Their permissions are `<name>:read|write|manage`; the returned list above
  // stays the permissions of this repository only, for the generated types.
  const extraPermissions = dirs.flatMap((d) => ['read', 'write', 'manage'].map((v) => `${basename(resolve(d))}:${v}`));
  const languages = readdirSync(resolve(import.meta.dirname, 'locales')).map((f) => f.replace('.json', ''));

  const load = (name: string, dir: string, views: string): Module => {
    const at = `${name}/ui`;
    const d: Declared = json(`${dir}/ui.json`);
    const known = (what: object, keys: string[], where: string) => {
      for (const k of Object.keys(what)) if (!keys.includes(k)) problems.push(`${where}: unknown field "${k}"`);
    };
    const view = (v: string) => {
      const file = `${views}/${v}.tsx`;
      if (!existsSync(file)) problems.push(`${at}/ui.json: there is no ${v}.tsx`);
      return file;
    };
    known(d, ['entries', 'opens', 'pages', 'slots', '$schema'], `${at}/ui.json`);

    const locales: Module['locales'] = {};
    for (const f of existsSync(`${dir}/locales`) ? readdirSync(`${dir}/locales`) : []) locales[f.replace('.json', '')] = json(`${dir}/locales/${f}`);
    const source = locales[DEFAULT] ?? {};
    if (!locales[DEFAULT]) problems.push(`${at}/locales: ${DEFAULT}.json is missing`);
    const keys = new Map(Object.entries(source).map(([k, v]) => [base(k), v]));
    for (const [language, texts] of Object.entries(locales)) {
      if (!languages.includes(language)) problems.push(`${at}/locales/${language}.json: the interface has no such language`);
      for (const [k, v] of Object.entries(texts)) {
        const original = keys.get(base(k));
        if (original === undefined) problems.push(`${at}/locales/${language}.json: "${k}" is not in ${DEFAULT}.json`);
        else if (holes(original) !== holes(v)) problems.push(`${at}/locales/${language}.json: "${k}" must use {{${holes(original)}}}`);
      }
    }
    for (const language of languages) {
      const have = new Set(Object.keys(locales[language] ?? {}).map(base));
      const n = [...keys.keys()].filter((k) => !have.has(k)).length;
      if (n) missing.push(`${name}: ${n} texts are not in ${language} yet`);
    }

    const allowed = (needs: string | undefined, where: string) => {
      const full = needs && `${name}:${needs}`;
      if (full && !permissions.includes(full) && !extraPermissions.includes(full)) problems.push(`${where}: no operation asks for the permission "${full}"`);
      return full;
    };
    const labels = ({ icon, title }: { icon?: string; title?: string }, where: string) => {
      if (title && !keys.has(title)) problems.push(`${where}: the title "${title}" is not in ${DEFAULT}.json`);
      if (icon && !(icon in icons)) problems.push(`${where}: lucide-react has no icon "${icon}"`);
    };

    const pages = (d.pages ?? []).map((p, i) => {
      const where = `${at}/ui.json, pages[${i}]`;
      known(p, ['area', 'menu', 'needs', 'path', 'side', 'view', 'whole'], where);
      const id = p.area ?? 'app';
      const area = areas[id];
      if (!area) problems.push(`${where}: there is no area "${id}", only ${Object.keys(areas).join(', ')}`);
      const needs = allowed(p.needs, where);
      if (p.menu) {
        known(p.menu, ['group', 'icon', 'order', 'title'], where);
        const { group } = p.menu;
        if (!p.menu.title) problems.push(`${where}: the menu entry has no title`);
        labels(p.menu, where);
        if (group && area && !area.groups.includes(group)) problems.push(`${where}: area "${id}" has no group "${group}", only ${area.groups.join(', ')}`);
        if (p.path?.includes(':')) problems.push(`${where}: an address with a parameter cannot be in the menu`);
      }
      return { area: id, file: view(p.view), href: `${area?.path ?? ''}/${name}${p.path ?? ''}`, menu: p.menu, needs, side: p.side && view(p.side), whole: p.whole };
    });
    let entries: Module['entries'];
    if (d.entries) {
      known(d.entries, ['from', 'needs'], `${at}/ui.json, entries`);
      entries = { file: `${views}/${d.entries.from}.ts`, needs: allowed(d.entries.needs, `${at}/ui.json, entries`) };
      if (!existsSync(entries.file)) problems.push(`${at}/ui.json: there is no ${d.entries.from}.ts`);
    }
    const slots = (d.slots ?? []).map((p, i) => {
      const where = `${at}/ui.json, slots[${i}]`;
      known(p, ['icon', 'into', 'match', 'needs', 'order', 'title', 'view'], where);
      labels(p, where);
      return { ...p, file: view(p.view), needs: allowed(p.needs, where) };
    });
    const opens = Object.fromEntries(Object.entries(d.opens ?? {}).map(([s, o]) => [`${name}.${s}`, o]));
    for (const [s, o] of Object.entries(opens)) {
      known(o, ['firstPartyOnly', 'props', 'shape'], `${at}/ui.json, opens "${s}"`);
      if (!SHAPES.includes(o.shape)) problems.push(`${at}/ui.json: slot "${s}" needs a shape: ${SHAPES.join(', ')}`);
      for (const [k, v] of Object.entries(o.props ?? {})) if (!['boolean', 'number', 'string'].includes(v)) problems.push(`${at}/ui.json: slot "${s}" passes "${k}" as ${v}; pass ids and plain values only`);
    }
    return { dir, entries, locales, name, opens, pages, slots };
  };

  const modules = [load(SHELL, import.meta.dirname, resolve(import.meta.dirname, 'src/views'))];
  for (const name of readdirSync(modulesDir).sort()) {
    const dir = `${modulesDir}/${name}/ui`;
    if (!existsSync(`${dir}/ui.json`)) continue;
    if (name === SHELL || Object.values(areas).some((a) => a.path === `/${name}`)) problems.push(`${name}: the name belongs to the interface`);
    modules.push(load(name, dir, dir));
  }
  const taken = new Set(modules.map((m) => m.name));
  for (const path of dirs) {
    const at = resolve(path);
    const name = basename(at);
    if (taken.has(name)) {
      problems.push(`${name}: the name is already used by another module`);
      continue;
    }
    taken.add(name);
    const dir = `${at}/ui`;
    if (!existsSync(`${dir}/ui.json`)) continue;
    if (name === SHELL || Object.values(areas).some((a) => a.path === `/${name}`)) problems.push(`${name}: the name belongs to the interface`);
    modules.push({ ...load(name, dir, dir), extra: true });
  }
  if (pluginsDir && existsSync(pluginsDir)) {
    for (const name of readdirSync(pluginsDir).sort()) {
      const dir = `${pluginsDir}/${name}/ui`;
      if (!existsSync(`${dir}/ui.json`)) continue;
      if (name === SHELL || Object.values(areas).some((a) => a.path === `/${name}`)) {
        problems.push(`${name}: the name belongs to the interface`);
        continue;
      }
      if (taken.has(name)) {
        problems.push(`${name}: the name is already used by another module`);
        continue;
      }
      taken.add(name);
      const m = load(name, dir, dir);
      if (m.pages.length > 0 || Object.keys(m.opens).length > 0 || m.entries !== undefined)
        problems.push(`${name}/ui/ui.json: first-party plugins may only declare slots`);
      modules.push({ ...m, firstPartyPlugin: true });
    }
  }
  const opened: Record<string, Opening> = Object.assign({}, ...modules.map((m) => m.opens));
  const matched = new Set<string>();
  for (const m of modules) {
    for (const p of m.slots) {
      const where = `${m.name}/ui/ui.json`;
      const opening = opened[p.into];
      const shape = opening?.shape;
      if (!shape) problems.push(`${where}: nobody opens the slot "${p.into}", only ${Object.keys(opened).join(', ')}`);
      if (opening?.firstPartyOnly && !m.firstPartyPlugin) problems.push(`${where}: slot "${p.into}" is reserved for first-party plugins`);
      if ((shape === 'panels' || shape === 'sections') && !p.title) problems.push(`${where}: "${p.into}" shows a title, so ${p.view} needs one`);
      if (shape === 'panels' && !p.icon) problems.push(`${where}: "${p.into}" shows an icon, so ${p.view} needs one`);
      if ((shape === 'match') !== Boolean(p.match)) problems.push(`${where}: ${p.view} ${p.match ? 'must not' : 'must'} say what it matches in "${p.into}"`);
      if (p.match) {
        if (m.firstPartyPlugin) {
          if (!p.match.startsWith(`plugins__${m.name}__`)) problems.push(`${where}: "${p.match}" must start with "plugins__${m.name}__"`);
        } else if (!p.match.startsWith(`${m.name}__`)) {
          problems.push(`${where}: "${p.match}" belongs to another module`);
        }
      }
      if (p.match && matched.has(p.into + p.match)) problems.push(`${where}: two pieces match "${p.match}" in "${p.into}"`);
      if (p.match) matched.add(p.into + p.match);
    }
  }
  const seen = new Set<string>();
  for (const p of modules.flatMap((m) => m.pages)) {
    if (seen.has(p.href)) problems.push(`two pages have the address ${p.href}`);
    seen.add(p.href);
  }
  return { areas, languages, missing, modules, opened, permissions, problems };
}

/**
 * Types for the SDK: text keys, permissions and slots, so that a typo does not compile.
 * By default only the modules of this repository: ui/src/types.gen.ts never
 * depends on a module outside it. A build with extra modules passes `true`
 * and writes the result to a temporary file for that build (see ui/modules.ts).
 */
export function types(d: ReturnType<typeof read>, withExtra = false) {
  const union = (all: string[]) => all.map((s) => JSON.stringify(s)).join(' | ') || 'never';
  const own = d.modules.filter((m) => withExtra || !m.extra || m.firstPartyPlugin);
  return [
    '// Written from the ui.json and locales of all modules. Do not edit.',
    'export interface Texts {',
    ...own.map((m) => `  ${m.name}: ${union([...new Set(Object.keys(m.locales[DEFAULT] ?? {}).map(base))])};`),
    '}',
    `export type Permission = ${union(d.permissions)};`,
    'export interface Slots {',
    ...Object.entries(d.opened)
      .filter(([s]) => withExtra || own.some((m) => s.startsWith(`${m.name}.`)))
      .map(([s, o]) => `  ${JSON.stringify(s)}: { shape: ${JSON.stringify(o.shape)}; props: { ${Object.entries(o.props ?? {}).map(([k, v]) => `${k}: ${v}`).join('; ')} } };`),
    '}',
    '',
  ].join('\n');
}
