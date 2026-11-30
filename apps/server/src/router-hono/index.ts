import type { Context } from 'hono';
import { Hono } from 'hono';

const app = new Hono();

const fetchWith = async (
  c: Context,
  importer: () => Promise<{
    default: { fetch: (request: Request) => Promise<Response> | Response };
  }>,
) => (await importer()).default.fetch(c.req.raw);

app.get('/health', (c) =>
  c.json({
    ok: true,
    service: '@nuevos/server',
  }),
);

app.all('/api/agent', (c) => fetchWith(c, () => import('./agent')));
app.all('/api/agent/*', (c) => fetchWith(c, () => import('./agent')));
app.all('/api/rag', (c) => fetchWith(c, () => import('./rag')));
app.all('/api/rag/*', (c) => fetchWith(c, () => import('./rag')));

export default app;
