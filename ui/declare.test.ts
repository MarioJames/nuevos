import { expect, test } from 'bun:test';
import { mkdirSync, mkdtempSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';

import { read } from './declare.ts';

const zh = { found_other: '找到 {{count}} 条', hello: '你好 {{name}}', title: '标题' };
const menu = { title: 'title' };
const cases: [string, Record<string, object>, string | undefined][] = [
  ['valid', { a: { pages: [{ menu: { ...menu, group: 'resources', icon: 'Blocks' }, view: 'V' }], opens: { s: { props: { id: 'string' }, shape: 'actions' } } }, b: { slots: [{ into: 'a.s', view: 'V' }] } }, undefined],
  ['area', { a: { pages: [{ area: 'front', view: 'V' }] } }, 'no area "front", only app, settings'],
  ['group', { a: { pages: [{ area: 'settings', menu: { ...menu, group: 'resources' }, view: 'V' }] } }, 'area "settings" has no group "resources"'],
  ['title', { a: { pages: [{ menu: { title: 'titel' }, view: 'V' }] } }, 'the title "titel" is not in zh-CN.json'],
  ['icon', { a: { pages: [{ menu: { ...menu, icon: 'Bloks' }, view: 'V' }] } }, 'no icon "Bloks"'],
  ['view', { a: { pages: [{ view: 'Nope' }] } }, 'there is no Nope.tsx'],
  ['side', { a: { pages: [{ side: 'Nope', view: 'V' }] } }, 'there is no Nope.tsx'],
  ['permission', { knowledge: { pages: [{ needs: 'raed', view: 'V' }] } }, 'permission "knowledge:raed"'],
  ['entries', { a: { entries: { from: 'menu' } } }, 'there is no menu.ts'],
  ['field', { a: { pages: [{ veiw: 'V', view: 'V' }] } }, 'unknown field "veiw"'],
  ['address twice', { a: { pages: [{ view: 'V' }, { view: 'V' }] } }, 'two pages have the address /a'],
  ['name of an area', { settings: { pages: [] } }, 'the name belongs to the interface'],
  ['slot nobody opens', { b: { slots: [{ into: 'a.x', view: 'V' }] } }, 'nobody opens the slot "a.x"'],
  ['panel without icon', { a: { opens: { s: { props: {}, shape: 'panels' } } }, b: { slots: [{ into: 'a.s', title: 'title', view: 'V' }] } }, 'shows an icon'],
  ['tool of another module', { a: { opens: { s: { props: {}, shape: 'match' } } }, b: { slots: [{ into: 'a.s', match: 'a__x', view: 'V' }] } }, 'belongs to another module'],
  ['object in a slot', { a: { opens: { s: { props: { m: 'Message' }, shape: 'actions' } } } }, 'pass ids and plain values only'],
];

const run = (modules: Record<string, object>, en?: object) => {
  const dir = mkdtempSync(`${tmpdir()}/declare-`);
  for (const [name, ui] of Object.entries(modules)) {
    mkdirSync(`${dir}/${name}/ui/locales`, { recursive: true });
    writeFileSync(`${dir}/${name}/ui/ui.json`, JSON.stringify(ui));
    writeFileSync(`${dir}/${name}/ui/V.tsx`, '');
    writeFileSync(`${dir}/${name}/ui/locales/zh-CN.json`, JSON.stringify(zh));
    if (en) writeFileSync(`${dir}/${name}/ui/locales/en-US.json`, JSON.stringify(en));
  }
  const d = read(dir);
  rmSync(dir, { recursive: true });
  return d;
};

for (const [name, modules, want] of cases)
  test(name, () => {
    const { problems } = run(modules);
    if (want) expect(problems.join('\n')).toContain(want);
    else expect(problems).toEqual([]);
  });

const moduleAt = (dir: string, ui: object) => {
  mkdirSync(`${dir}/ui/locales`, { recursive: true });
  writeFileSync(`${dir}/ui/ui.json`, JSON.stringify(ui));
  writeFileSync(`${dir}/ui/V.tsx`, '');
  writeFileSync(`${dir}/ui/locales/zh-CN.json`, JSON.stringify(zh));
  writeFileSync(`${dir}/ui/locales/en-US.json`, JSON.stringify({ ...zh, hello: 'Hi {{name}}', title: 'T', found_other: '{{count}} hits' }));
};

test('an extra directory is read', () => {
  const base = mkdtempSync(`${tmpdir()}/declare-extra-`);
  const repo = `${base}/repo`;
  const hello = `${base}/outside/hello`;
  mkdirSync(repo, { recursive: true });
  moduleAt(hello, { pages: [{ menu: { ...menu, group: 'resources', icon: 'Blocks' }, view: 'V' }] });
  const d = read(repo, [hello]);
  expect(d.problems).toEqual([]);
  expect(d.modules.map((m) => m.name)).toContain('hello');
  expect(d.modules.find((m) => m.name === 'hello')?.extra).toBe(true);
  expect(d.modules.find((m) => m.name === 'hello')?.pages[0].href).toBe('/hello');
  expect(d.modules.find((m) => m.name === 'hello')?.pages[0].file).toBe(`${hello}/ui/V.tsx`);
  rmSync(base, { recursive: true });
});

test('an extra name clash is a problem', () => {
  const base = mkdtempSync(`${tmpdir()}/declare-extra-`);
  const repo = `${base}/repo`;
  moduleAt(`${repo}/a`, {});
  const clash = `${base}/outside/a`;
  moduleAt(clash, {});
  expect(read(repo, [clash]).problems.join('\n')).toContain('the name is already used');
  const one = `${base}/one/hello`;
  const two = `${base}/two/hello`;
  moduleAt(one, {});
  moduleAt(two, {});
  const d = read(repo, [one, two]);
  expect(d.problems.join('\n')).toContain('the name is already used');
  expect(d.modules.filter((m) => m.name === 'hello')).toHaveLength(1);
  rmSync(base, { recursive: true });
});

test('translations', () => {
  const all = run({ a: {} }, { found_one: '{{count}} hit', found_other: '{{count}} hits', hello: 'Hi {{name}}', title: 'T' });
  expect([all.problems, all.missing]).toEqual([[], []]);
  expect(run({ a: {} }, { title: 'T' }).missing).toEqual(['a: 2 texts are not in en-US yet']);
  expect(run({ a: {} }, { helo: 'Hi' }).problems.join()).toContain('"helo" is not in zh-CN.json');
  expect(run({ a: {} }, { hello: 'Hi {{nmae}}' }).problems.join()).toContain('must use {{name}}');
});
