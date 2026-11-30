import { getLlmCallCount } from '@nuevos/agent-runtime';
import type { Context } from 'hono';

import { AgentRuntimeService } from '@/server/services/agentRuntime';

export async function runStep(c: Context): Promise<Response> {
  const startTime = Date.now();
  const body = await c.req.json().catch(() => null);
  if (!body) return c.json({ error: 'Invalid JSON body' }, 400);

  const {
    operationId,
    stepIndex = 0,
    context,
    humanInput,
    approvedToolCall,
    rejectionReason,
  } = { ...body, ...body.payload };

  if (!operationId) return c.json({ error: 'operationId is required' }, 400);

  try {
    const service = new AgentRuntimeService();
    const result = await service.executeStep({
      approvedToolCall,
      context,
      humanInput,
      operationId,
      rejectionReason,
      stepIndex,
    });

    const executionTime = Date.now() - startTime;
    return c.json({
      completed: result.state.status === 'done',
      error: result.state.status === 'error' ? result.state.error : undefined,
      executionTime,
      nextStepIndex: result.nextStepScheduled ? stepIndex + 1 : undefined,
      nextStepScheduled: result.nextStepScheduled,
      operationId,
      status: result.state.status,
      stepIndex,
      success: result.success,
      totalCost: result.state.cost?.total || 0,
      totalSteps: getLlmCallCount(result.state),
    });
  } catch (error: any) {
    return c.json(
      {
        error: error?.message ?? 'Step execution failed',
        executionTime: Date.now() - startTime,
        operationId,
        stepIndex,
      },
      500,
    );
  }
}

export function runStepHealth(c: Context): Response {
  return c.json({
    healthy: true,
    message: 'Agent execution service is running',
    service: '@nuevos/server',
    timestamp: new Date().toISOString(),
  });
}
