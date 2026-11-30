import type {
  AgentRuntimeContext,
  AgentState,
  InstructionExecutor,
  RuntimeConfig,
} from '@nuevos/agent-runtime';
import { ToolNameResolver } from '@nuevos/context-engine';
import { type ModelRuntime, type OnFinishData } from '@nuevos/model-runtime';
import { type ChatToolPayload, type ToolManifest } from '@nuevos/types';
import debug from 'debug';

import { ToolExecutionService, type ToolExecutionContext } from '@/server/services/toolExecution';

import { type IStreamEventManager } from './types';

const log = debug('nuevos-server:agent-runtime:executors');

export interface RuntimeExecutorContext {
  abortSignal?: AbortSignal;
  agentId?: string;
  model: string;
  modelRuntime: ModelRuntime;
  operationId: string;
  provider: string;
  serverDB?: any;
  streamManager?: IStreamEventManager;
  toolExecutionService?: ToolExecutionService;
  toolManifestMap?: Record<string, ToolManifest>;
  topicId?: string;
  userId?: string;
  workspaceId?: string;
}

/**
 * Build standard server-side instruction executors for `@nuevos/agent-runtime`.
 * Supports `call_llm`, `call_tool`, `call_tools_batch`, and `finish`.
 */
export const createRuntimeExecutors = (
  ctx: RuntimeExecutorContext,
): NonNullable<RuntimeConfig['executors']> => {
  const toolService = ctx.toolExecutionService ?? new ToolExecutionService();
  const toolNameResolver = new ToolNameResolver();

  const callLlm: InstructionExecutor = async (instruction, state) => {
    if (instruction.type !== 'call_llm') throw new Error('Expected a model instruction');
    const payload = instruction.payload;
    const messages = payload.messages ?? state.messages ?? [];
    const model = payload.model ?? ctx.model;

    log('[%s] Executing call_llm (model=%s, messages=%d)', ctx.operationId, model, messages.length);

    let completion: OnFinishData | undefined;
    const response = await ctx.modelRuntime.chat(
      { messages, model, stream: true, tools: payload.tools },
      {
        callback: { onFinal: (result) => { completion = result; } },
        signal: ctx.abortSignal,
        user: ctx.userId,
      },
    );

    if (!response.ok) throw new Error(`Model returned HTTP ${response.status}`);
    const reader = response.body?.getReader();
    if (reader) {
      try {
        while (!(await reader.read()).done) {
          // Draining the response completes the provider callbacks.
        }
      } finally {
        reader.releaseLock();
      }
    }
    if (!completion) throw new Error('Model stream ended without a completion');
    if (completion.error) throw completion.error;
    const { text: content, toolsCalling: messageToolCalls = [] } = completion;
    const toolCalls = toolNameResolver.resolve(messageToolCalls, ctx.toolManifestMap ?? {});
    if (toolCalls.length !== messageToolCalls.length) {
      throw new Error('Model requested a tool outside the operation manifest');
    }
    const assistantMessage = {
      content,
      role: 'assistant',
      ...(messageToolCalls.length > 0 && { tool_calls: messageToolCalls }),
    };

    const nextState: AgentState = {
      ...state,
      messages: [...state.messages, assistantMessage],
    };

    if (ctx.streamManager) {
      await ctx.streamManager.publishStreamChunk(ctx.operationId, state.stepCount, {
        content,
        chunkType: 'text',
      });
    }

    const nextContext: AgentRuntimeContext = {
      payload: {
        hasToolsCalling: toolCalls.length > 0,
        parentMessageId: state.operationId,
        result: { content, tool_calls: messageToolCalls },
        toolsCalling: toolCalls,
      },
      phase: 'llm_result',
      session: {
        messageCount: nextState.messages.length,
        sessionId: ctx.operationId,
        status: nextState.status,
        stepCount: nextState.stepCount,
      },
    };

    return {
      events: [{ chunk: content, type: 'llm_stream' }],
      newState: nextState,
      nextContext,
    };
  };

  const executeSingleTool = async (toolPayload: ChatToolPayload) => {
    const execCtx: ToolExecutionContext = {
      abortSignal: ctx.abortSignal,
      agentId: ctx.agentId,
      operationId: ctx.operationId,
      serverDB: ctx.serverDB,
      toolManifestMap: ctx.toolManifestMap ?? {},
      topicId: ctx.topicId,
      userId: ctx.userId,
      workspaceId: ctx.workspaceId,
    };
    return toolService.executeTool(toolPayload, execCtx);
  };

  const callTool: InstructionExecutor = async (instruction, state) => {
    if (instruction.type !== 'call_tool') throw new Error('Expected a tool instruction');
    const { parentMessageId, toolCalling: payload } = instruction.payload;
    const result = await executeSingleTool(payload);

    const toolMessage: any = {
      content: result.content,
      role: 'tool',
      tool_call_id: payload.id,
    };

    const nextState: AgentState = {
      ...state,
      messages: [...state.messages, toolMessage],
    };

    const nextContext: AgentRuntimeContext = {
      payload: {
        data: result.state,
        executionTime: result.executionTime,
        isSuccess: result.success,
        parentMessageId,
        toolCall: payload,
        toolCallId: payload.id,
      },
      phase: 'tool_result',
      session: {
        messageCount: nextState.messages.length,
        sessionId: ctx.operationId,
        status: nextState.status,
        stepCount: nextState.stepCount,
      },
    };

    return {
      events: [{ id: payload.id, result, type: 'tool_result' }],
      newState: nextState,
      nextContext,
    };
  };

  const callToolsBatch: InstructionExecutor = async (instruction, state) => {
    if (instruction.type !== 'call_tools_batch') throw new Error('Expected a batch tool instruction');
    const { parentMessageId, toolsCalling: payloads } = instruction.payload as {
      parentMessageId: string;
      toolsCalling: ChatToolPayload[];
    };
    const results = await Promise.all(
      payloads.map(async (toolPayload) => ({
        result: await executeSingleTool(toolPayload),
        toolCall: toolPayload,
      })),
    );

    const toolMessages = results.map(({ result, toolCall }) => ({
      content: result.content,
      role: 'tool',
      tool_call_id: toolCall.id,
    }));

    const nextState: AgentState = {
      ...state,
      messages: [...state.messages, ...toolMessages],
    };

    const nextContext: AgentRuntimeContext = {
      payload: {
        parentMessageId,
        toolCount: results.length,
        toolResults: results.map(({ result, toolCall }) => ({
          data: result.state,
          executionTime: result.executionTime,
          isSuccess: result.success,
          toolCall,
          toolCallId: toolCall.id,
        })),
      },
      phase: 'tools_batch_result',
      session: {
        messageCount: nextState.messages.length,
        sessionId: ctx.operationId,
        status: nextState.status,
        stepCount: nextState.stepCount,
      },
    };

    return {
      events: [],
      newState: nextState,
      nextContext,
    };
  };

  const finish: InstructionExecutor = async (instruction, state) => {
    const payload = (instruction as any).payload ?? {};
    const nextState: AgentState = {
      ...state,
      status: 'done',
    };

    return {
      events: [
        {
          finalState: nextState,
          reason: payload.reason ?? 'completed',
          reasonDetail: payload.reasonDetail,
          type: 'done',
        },
      ],
      newState: nextState,
    };
  };

  return {
    call_llm: callLlm,
    call_tool: callTool,
    call_tools_batch: callToolsBatch,
    finish,
  };
};
