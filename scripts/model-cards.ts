// Writes models/<provider>/models.json from the model list of LobeHub
// (packages/model-bank), so that new models arrive without typing them in:
//
//   bun scripts/model-cards.ts <lobehub checkout> [--since YYYY-MM-DD]
//
// Only chat models released on or after --since are kept; the default is one
// year before today. "protocol" and "base_url" of a file and the fields of a
// model that this script does not write ("protocol", "base_url", "effort",
// "thinking") are kept from the existing file, so what a provider package
// decided stays. A new file starts with the wire format; its package then
// names its own protocol.
import { existsSync, mkdirSync, readFileSync, writeFileSync } from 'node:fs';
import { join, resolve } from 'node:path';

interface Provider {
  dir: string; // models/<dir>
  from: string; // below packages/model-bank/src/aiModels
  protocol: string; // for a new file
  baseURL: string; // for a new file
  keep?: RegExp; // ids to keep, all when missing
  fresh?: Record<string, string>; // fields of a model that the file does not have yet
}

const providers: Provider[] = [
  // Claude models before 5 do not think unless they are told to.
  { baseURL: 'https://api.anthropic.com', dir: 'anthropic', fresh: { thinking: 'adaptive' }, from: 'anthropic.ts', protocol: 'claude' },
  { baseURL: 'https://api.openai.com/v1', dir: 'openai', from: 'openai/index.ts', protocol: 'openai-responses' },
  { baseURL: 'https://api.minimaxi.com/v1', dir: 'minimax', from: 'minimax.ts', protocol: 'openai-chat' },
  { baseURL: 'https://dashscope.aliyuncs.com/compatible-mode/v1', dir: 'qwen', from: 'qwen/index.ts', keep: /^(qwen|qwq|qvq)/, protocol: 'openai-chat' },
  { baseURL: 'https://ark.cn-beijing.volces.com/api/v3', dir: 'doubao', from: 'volcengine/index.ts', keep: /^doubao-/, protocol: 'openai-chat' },
  { baseURL: 'https://api.deepseek.com/v1', dir: 'deepseek', from: 'deepseek.ts', protocol: 'openai-chat' },
  { baseURL: 'https://open.bigmodel.cn/api/paas/v4', dir: 'glm', from: 'zhipu/index.ts', protocol: 'openai-chat' },
  { baseURL: 'https://api.moonshot.cn/v1', dir: 'kimi', from: 'moonshot.ts', protocol: 'openai-chat' },
];

interface Source {
  abilities?: { vision?: boolean };
  config?: { deploymentName?: string };
  contextWindowTokens?: number;
  id: string;
  maxOutput?: number;
  releasedAt?: string;
  type: string;
}

interface Card {
  id: string;
  released: string;
  context_window: number;
  max_output_tokens: number;
  images?: boolean;
  [kept: string]: unknown;
}

const args = process.argv.slice(2);
const at = args.indexOf('--since');
const lastYear = new Date();
lastYear.setFullYear(lastYear.getFullYear() - 1);
const since = at >= 0 ? args[at + 1] : lastYear.toISOString().slice(0, 10);
const checkout = args.find((a, i) => !a.startsWith('--') && i !== at + 1);
if (!checkout || !/^\d{4}-\d{2}-\d{2}$/.test(since ?? '')) {
  console.error('usage: bun scripts/model-cards.ts <lobehub checkout> [--since YYYY-MM-DD]');
  process.exit(2);
}

const root = resolve(import.meta.dir, '..');
for (const p of providers) {
  const source: Source[] = (await import(join(resolve(checkout), 'packages/model-bank/src/aiModels', p.from))).default;
  const file = join(root, 'models', p.dir, 'models.json');
  const old: { protocol?: string; base_url?: string; models?: Card[] } = existsSync(file) ? JSON.parse(readFileSync(file, 'utf8')) : {};
  const before = new Map((old.models ?? []).map((m) => [m.id, m]));
  const models: Card[] = [];
  for (const m of source) {
    // The provider's API takes the deployment name where the list has one.
    const id = m.config?.deploymentName ?? m.id;
    if (m.type !== 'chat' || !m.releasedAt || m.releasedAt < since! || !m.contextWindowTokens) continue;
    if ((p.keep && !p.keep.test(id)) || models.some((c) => c.id === id)) continue;
    const kept = before.get(id) ?? p.fresh ?? {};
    models.push({
      id,
      released: m.releasedAt,
      context_window: m.contextWindowTokens,
      max_output_tokens: m.maxOutput ?? 0,
      ...(m.abilities?.vision ? { images: true } : {}),
      ...Object.fromEntries(['protocol', 'base_url', 'effort', 'thinking'].flatMap((k) => (k in kept ? [[k, kept[k]]] : []))),
    });
  }
  models.sort((a, b) => b.released.localeCompare(a.released) || a.id.localeCompare(b.id));
  mkdirSync(join(root, 'models', p.dir), { recursive: true });
  const out = { protocol: old.protocol ?? p.protocol, base_url: old.base_url ?? p.baseURL, models };
  const lines = models.map((m) => '    ' + JSON.stringify(m).replaceAll('":', '": ').replaceAll(',"', ', "'));
  writeFileSync(file, `{\n  "protocol": ${JSON.stringify(out.protocol)},\n  "base_url": ${JSON.stringify(out.base_url)},\n  "models": [\n${lines.join(',\n')}\n  ]\n}\n`);
  console.log(`${p.dir}: ${models.length} models since ${since}`);
}
