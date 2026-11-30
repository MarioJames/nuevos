import { DEFAULT_TOOL_RESULT_MAX_LENGTH, truncateToolResult } from '@nuevos/prompts/toolResult';
import { type ChatToolPayload } from '@nuevos/types';
import debug from 'debug';

import { BuiltinToolsExecutor } from './builtin';
import { classifyToolError } from './errorClassification';
import {
  type IToolExecutor,
  type ToolExecutionContext,
  type ToolExecutionResult,
  type ToolExecutionResultResponse,
} from './types';

export { BuiltinToolsExecutor } from './builtin';
export {
  getServerRuntime,
  getServerRuntimeIdentifiers,
  hasServerRuntime,
  registerServerRuntime,
  registerServerRuntimes,
} from './serverRuntimes';
export type {
  IToolExecutor,
  ToolExecutionContext,
  ToolExecutionResult,
  ToolExecutionResultResponse,
} from './types';

const log = debug('nuevos-server:tool-execution-service');
const TOOL_ERROR_MESSAGE_MAX_LENGTH = 4000;

export interface ToolExecutionServiceDeps {
  builtinToolsExecutor?: BuiltinToolsExecutor;
  customExecutors?: Record<string, IToolExecutor>;
}

export class ToolExecutionService {
  private builtinToolsExecutor: BuiltinToolsExecutor;
  private customExecutors: Record<string, IToolExecutor>;

  constructor(deps: ToolExecutionServiceDeps = {}) {
    this.builtinToolsExecutor = deps.builtinToolsExecutor ?? new BuiltinToolsExecutor();
    this.customExecutors = deps.customExecutors ?? {};
  }

  async executeTool(
    payload: ChatToolPayload,
    context: ToolExecutionContext,
  ): Promise<ToolExecutionResultResponse> {
    const { identifier, apiName, type } = payload;
    const startTime = Date.now();

    log('Executing tool: %s:%s (type: %s)', identifier, apiName, type);

    try {
      const executor = this.customExecutors[type as string] ?? this.builtinToolsExecutor;
      const data: ToolExecutionResult = await executor.execute(payload, context);
      const executionTime = Date.now() - startTime;

      const truncatedContent = context.skipResultTruncation
        ? data.content
        : truncateToolResult(data.content, context.toolResultMaxLength ?? DEFAULT_TOOL_RESULT_MAX_LENGTH);

      if (!data.success) {
        const normalized = classifyToolError(data.errorData ?? data.error ?? data.content);
        return {
          ...data,
          content: truncatedContent,
          error: {
            code: normalized.code,
            kind: normalized.kind,
            message: truncateToolResult(normalized.message, TOOL_ERROR_MESSAGE_MAX_LENGTH),
          },
          executionTime,
        };
      }

      return {
        ...data,
        content: truncatedContent,
        executionTime,
      };
    } catch (error) {
      const executionTime = Date.now() - startTime;
      const message = error instanceof Error ? error.message : String(error);
      const normalized = classifyToolError(error);
      return {
        content: context.skipResultTruncation ? message : truncateToolResult(message),
        error: {
          code: normalized.code,
          kind: normalized.kind,
          message: truncateToolResult(normalized.message, TOOL_ERROR_MESSAGE_MAX_LENGTH),
        },
        executionTime,
        success: false,
      };
    }
  }
}
