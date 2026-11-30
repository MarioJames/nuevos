import type { NuevosDatabase } from '@nuevos/database';
import type { ChatToolPayload, ToolManifest } from '@nuevos/types';

export interface ToolExecutionContext {
  abortSignal?: AbortSignal;
  agentId?: string;
  assistantMessageId?: string;
  executionTimeoutMs?: number;
  operationId?: string;
  rootOperationId?: string;
  serverDB?: NuevosDatabase;
  skipResultTruncation?: boolean;
  toolManifestMap: Record<string, ToolManifest>;
  toolMessageId?: string;
  toolResultMaxLength?: number;
  topicId?: string;
  userId?: string;
  workspaceId?: string;
}

export interface ToolExecutionResult {
  content: string;
  deferred?: boolean;
  error?: any;
  errorData?: any;
  state?: any;
  success: boolean;
  toolMessageId?: string;
}

export interface ToolExecutionResultResponse extends ToolExecutionResult {
  executionTime: number;
}

export interface IToolExecutor {
  execute: (payload: ChatToolPayload, context: ToolExecutionContext) => Promise<ToolExecutionResult>;
}
