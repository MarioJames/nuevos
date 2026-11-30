import debug from 'debug';
import type { Context } from 'hono';

import { AgentRuntimeService } from '@/server/services/agentRuntime';

const log = debug('nuevos-server:agent:exec');

export async function execAgent(c: Context): Promise<Response> {
  const startTime = Date.now();
  const body = await c.req.json().catch(() => null);
  if (!body) return c.json({ error: 'Invalid JSON body' }, 400);

  const {
    userId,
    agentId,
    prompt,
    messages,
    model = 'gpt-4o-mini',
    provider = 'openai',
    systemRole,
    maxSteps,
    autoStart = true,
    sync = false,
    topicId,
    workspaceId,
  } = body as Record<string, any>;

  if (!userId) return c.json({ error: 'userId is required' }, 400);
  const initialMessages = Array.isArray(messages)
    ? messages
    : prompt
      ? [{ content: String(prompt), role: 'user' }]
      : null;
  if (!initialMessages) return c.json({ error: 'prompt or messages is required' }, 400);

  try {
    const service = new AgentRuntimeService();
    const result = sync
      ? await service.executeSync({
          agentId,
          initialMessages,
          maxSteps,
          model,
          provider,
          systemRole,
          topicId,
          userId,
          workspaceId,
        })
      : await service.createOperation({
          agentId,
          autoStart,
          initialMessages,
          maxSteps,
          model,
          provider,
          systemRole,
          topicId,
          userId,
          workspaceId,
        });

    const executionTime = Date.now() - startTime;
    log('execAgent completed in %dms (%s)', executionTime, result.operationId);
    return c.json({ ...result, executionTime });
  } catch (error) {
    const executionTime = Date.now() - startTime;
    const message = error instanceof Error ? error.message : 'unknown error';
    return c.json({ error: message, executionTime }, 500);
  }
}
