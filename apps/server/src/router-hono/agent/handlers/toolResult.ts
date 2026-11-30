import type { Context } from 'hono';

import { AgentRuntimeService } from '@/server/services/agentRuntime';

export async function toolResult(c: Context): Promise<Response> {
  const body = await c.req.json().catch(() => null);
  if (!body?.operationId || !body?.callId) {
    return c.json({ error: 'operationId and callId are required' }, 400);
  }

  const service = new AgentRuntimeService();
  await service.deliverToolResult({
    callId: body.callId,
    content: typeof body.content === 'string' ? body.content : JSON.stringify(body.content ?? ''),
    error: body.error,
    operationId: body.operationId,
    success: body.success !== false,
  });

  return c.json({ ok: true });
}
