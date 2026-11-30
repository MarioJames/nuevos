import type { Context } from 'hono';

import { AgentRuntimeService } from '@/server/services/agentRuntime';

export async function finalizeAbandoned(c: Context): Promise<Response> {
  const body = await c.req.json().catch(() => null);
  if (!body?.operationId) {
    return c.json({ error: 'operationId is required' }, 400);
  }

  const service = new AgentRuntimeService();
  const result = await service.finalizeAbandoned(body.operationId, body.reason);
  return c.json(result);
}
