import type { Context } from 'hono';

export async function reapOperations(c: Context): Promise<Response> {
  return c.json({
    ok: true,
    reaped: 0,
    timestamp: new Date().toISOString(),
  });
}
