import {
  AgentRuntime,
  type AgentRuntimeContext,
  type AgentState,
  GeneralChatAgent,
} from '@nuevos/agent-runtime';
import { ToolsEngine } from '@nuevos/context-engine';
import { type NuevosDatabase } from '@nuevos/database';
import { type ModelRuntime } from '@nuevos/model-runtime';
import { nanoid } from '@nuevos/utils';
import debug from 'debug';

import { getServerDB } from '@/database/core/db-adaptor';
import { appEnv } from '@/envs/app';
import {
  AgentRuntimeCoordinator,
  createRuntimeExecutors,
} from '@/server/modules/AgentRuntime';
import { getAgentRuntimeRedisClient } from '@/server/modules/AgentRuntime/redis';
import {
  initModelRuntimeFromDB,
  initModelRuntimeWithUserPayload,
} from '@/server/modules/ModelRuntime';
import { QueueService } from '@/server/services/queue';
import { LocalQueueServiceImpl } from '@/server/services/queue/impls';
import { ToolExecutionService } from '@/server/services/toolExecution';

import type {
  CreateOperationParams,
  CreateOperationResult,
  ExecuteStepParams,
  ExecuteStepResult,
  OperationStatusResult,
} from './types';

const log = debug('nuevos-server:agent-runtime-service');

export interface AgentRuntimeServiceOptions {
  coordinator?: AgentRuntimeCoordinator;
  db?: NuevosDatabase;
  modelRuntime?: ModelRuntime;
  queueService?: QueueService;
  toolExecutionService?: ToolExecutionService;
}

/**
 * Core server-side Agent Runtime Harness orchestrator.
 */
export class AgentRuntimeService {
  private coordinator: AgentRuntimeCoordinator;
  private db?: NuevosDatabase;
  private modelRuntimeOverride?: ModelRuntime;
  private queueService: QueueService;
  private toolExecutionService: ToolExecutionService;

  constructor(options: AgentRuntimeServiceOptions = {}) {
    this.coordinator = options.coordinator ?? new AgentRuntimeCoordinator();
    this.db = options.db;
    this.modelRuntimeOverride = options.modelRuntime;
    this.queueService = options.queueService ?? new QueueService();
    this.toolExecutionService = options.toolExecutionService ?? new ToolExecutionService();
    const queue = this.queueService.getImpl();
    if (queue instanceof LocalQueueServiceImpl) {
      queue.setExecutionCallback(async (operationId, stepIndex, context) => {
        try {
          await this.executeStep({ context, operationId, stepIndex });
        } catch (error) {
          await this.finalizeAbandoned(operationId, error instanceof Error ? error.message : 'Execution failed');
          throw error;
        }
      });
    }

  }

  private getStepEndpoint(): string {
    const base = (appEnv.APP_URL || 'http://127.0.0.1:3011').replace(/\/$/, '');
    return `${base}/api/agent/run`;
  }

  private async resolveModelRuntime(
    userId: string,
    provider: string,
    workspaceId?: string,
  ): Promise<ModelRuntime> {
    if (this.modelRuntimeOverride) return this.modelRuntimeOverride;
    const db = this.db ?? (process.env.DATABASE_URL ? await getServerDB() : undefined);
    if (db) return initModelRuntimeFromDB(db, userId, provider, workspaceId);
    return initModelRuntimeWithUserPayload(provider, {}, { userId, workspaceId });
  }

  async createOperation(params: CreateOperationParams): Promise<CreateOperationResult> {
    const operationId = params.operationId ?? `op_${nanoid()}`;
    const messages = params.systemRole
      ? [{ content: params.systemRole, role: 'system' }, ...params.initialMessages]
      : [...params.initialMessages];

    const initialState: AgentState = {
      cost: {
        calculatedAt: new Date().toISOString(),
        currency: 'USD',
        llm: { byModel: [], currency: 'USD', total: 0 },
        tools: { byTool: [], currency: 'USD', total: 0 },
        total: 0,
      },
      createdAt: new Date().toISOString(),
      lastModified: new Date().toISOString(),
      maxSteps: params.maxSteps ?? 20,
      messages,
      modelRuntimeConfig: {
        model: params.model,
        provider: params.provider,
      },
      operationId,
      status: 'running',
      stepCount: 0,
      toolManifestMap: params.toolManifestMap ?? {},
      usage: {
        humanInteraction: {
          approvalRequests: 0,
          promptRequests: 0,
          selectRequests: 0,
          totalWaitingTimeMs: 0,
        },
        llm: { apiCalls: 0, processingTimeMs: 0, tokens: { input: 0, output: 0, total: 0 } },
        tools: { byTool: [], totalCalls: 0, totalTimeMs: 0 },
      },
    };

    await this.coordinator.createAgentOperation(operationId, {
      agentConfig: { agentId: params.agentId, topicId: params.topicId },
      modelRuntimeConfig: { model: params.model, provider: params.provider },
      userId: params.userId,
      workspaceId: params.workspaceId,
    });
    await this.coordinator.saveAgentState(operationId, initialState);

    log('[%s] Operation created (provider=%s, model=%s)', operationId, params.provider, params.model);

    const initialContext: AgentRuntimeContext = {
      payload: {
        isFirstMessage: true,
        message: messages.at(-1),
      },
      phase: 'init',
      session: {
        messageCount: messages.length,
        sessionId: operationId,
        status: 'running',
        stepCount: 0,
      },
    };

    if (params.autoStart !== false) {
      await this.queueService.scheduleMessage({
        context: initialContext,
        endpoint: this.getStepEndpoint(),
        operationId,
        stepIndex: 0,
      });
    }

    return {
      autoStarted: params.autoStart !== false,
      operationId,
      status: initialState.status,
    };
  }

  async executeStep(params: ExecuteStepParams, scheduleNext = true): Promise<ExecuteStepResult> {
    const { operationId, stepIndex = 0 } = params;
    const [state, metadata] = await Promise.all([
      this.coordinator.loadAgentState(operationId),
      this.coordinator.getOperationMetadata(operationId),
    ]);

    if (!state || !metadata?.userId) {
      throw new Error(`Operation ${operationId} not found`);
    }

    const provider =
      state.modelRuntimeConfig?.provider ?? metadata.modelRuntimeConfig?.provider ?? 'openai';
    const model =
      state.modelRuntimeConfig?.model ?? metadata.modelRuntimeConfig?.model ?? 'gpt-4o-mini';

    const modelRuntime = await this.resolveModelRuntime(
      metadata.userId,
      provider,
      metadata.workspaceId,
    );

    const manifests = state.toolManifestMap ?? {};
    const tools = new ToolsEngine({ manifestSchemas: Object.values(manifests) }).generateTools({
      model,
      provider,
      toolIds: Object.keys(manifests),
    });

    const agent = new GeneralChatAgent({
      agentConfig: { maxSteps: state.maxSteps ?? 20 },
      modelRuntimeConfig: { model, provider },
      operationId,
      tools,
    });

    const executors = createRuntimeExecutors({
      agentId: metadata.agentConfig?.agentId,
      model,
      modelRuntime,
      operationId,
      provider,
      serverDB: this.db ?? (process.env.DATABASE_URL ? await getServerDB() : undefined),
      toolExecutionService: this.toolExecutionService,
      toolManifestMap: state.toolManifestMap,
      topicId: metadata.agentConfig?.topicId,
      userId: metadata.userId,
      workspaceId: metadata.workspaceId,
    });

    const runtime = new AgentRuntime(agent, { executors });
    const context: AgentRuntimeContext = params.context ?? {
      payload: {
        approvedToolCall: params.approvedToolCall,
        humanInput: params.humanInput,
        rejectionReason: params.rejectionReason,
      },
      phase: state.stepCount === 0 ? 'init' : 'user_input',
      session: {
        messageCount: state.messages.length,
        sessionId: operationId,
        status: state.status,
        stepCount: state.stepCount,
      },
    };

    const stepResult = await runtime.step(state, context);
    const nextState = stepResult.newState;
    const nextContext = stepResult.nextContext;

    await this.coordinator.saveStepResult(operationId, {
      events: stepResult.events,
      executionTime: 0,
      newState: nextState,
      nextContext,
      stepIndex,
    });

    const shouldSchedule = scheduleNext && nextState.status === 'running' && !!nextContext;

    if (shouldSchedule) {
      await this.queueService.scheduleMessage({
        context: nextContext,
        endpoint: this.getStepEndpoint(),
        operationId,
        stepIndex: stepIndex + 1,
      });
    }

    return {
      nextContext,
      nextStepScheduled: shouldSchedule,
      operationId,
      state: nextState,
      stepIndex,
      success: nextState.status !== 'error',
    };
  }

  async executeSync(params: CreateOperationParams): Promise<OperationStatusResult> {
    const created = await this.createOperation({ ...params, autoStart: false });
    let stepIndex = 0;
    let nextContext: AgentRuntimeContext | undefined;

    for (;;) {
      const res = await this.executeStep({
        context: nextContext,
        operationId: created.operationId,
        stepIndex,
      }, false);
      nextContext = res.nextContext;
      stepIndex += 1;
      if (res.state.status !== 'running' || !nextContext) {
        return {
          cost: res.state.cost,
          error: res.state.error,
          messages: res.state.messages,
          operationId: created.operationId,
          status: res.state.status,
          stepCount: res.state.stepCount,
          usage: res.state.usage,
        };
      }
    }

  }

  async getOperationStatus(operationId: string): Promise<OperationStatusResult | null> {
    const state = await this.coordinator.loadAgentState(operationId);
    if (!state) return null;

    return {
      cost: state.cost,
      error: state.error,
      messages: state.messages,
      operationId,
      status: state.status,
      stepCount: state.stepCount,
      usage: state.usage,
    };
  }

  async interruptOperation(operationId: string, reason = 'interrupted'): Promise<boolean> {
    const state = await this.coordinator.loadAgentState(operationId);
    if (!state) return false;

    const updated: AgentState = {
      ...state,
      lastModified: new Date().toISOString(),
      status: 'interrupted',
    };
    await this.coordinator.saveAgentState(operationId, updated);
    log('[%s] Operation interrupted (%s)', operationId, reason);
    return true;
  }

  async deliverToolResult(params: {
    callId: string;
    content: string;
    error?: unknown;
    operationId: string;
    success: boolean;
  }): Promise<void> {
    const redis = getAgentRuntimeRedisClient();
    if (!redis) {
      log('[%s] Redis unavailable; skipping async tool result LPUSH for %s', params.operationId, params.callId);
      return;
    }

    const payload = JSON.stringify({
      content: params.content,
      error: params.error,
      success: params.success,
      toolCallId: params.callId,
    });
    const key = `tool_result:${params.callId}`;
    await redis.lpush(key, payload);
    await redis.expire(key, 300);
  }

  async finalizeAbandoned(operationId: string, reason = 'abandoned') {
    const state = await this.coordinator.loadAgentState(operationId);
    if (!state) return { finalized: false, operationId, reason: 'not_found' };
    if (state.status !== 'running') {
      return { finalized: false, operationId, reason: `already_${state.status}` };
    }

    await this.coordinator.saveAgentState(operationId, {
      ...state,
      error: { message: reason, type: 'abandoned' },
      lastModified: new Date().toISOString(),
      status: 'error',
    });

    return { finalized: true, operationId, reason };
  }
}
