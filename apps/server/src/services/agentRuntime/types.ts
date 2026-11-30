import type { AgentRuntimeContext, AgentState } from '@nuevos/agent-runtime';
import type { ChatToolPayload, ToolManifest } from '@nuevos/types';

export interface CreateOperationParams {
  agentId?: string;
  autoStart?: boolean;
  initialMessages: any[];
  maxSteps?: number;
  model: string;
  operationId?: string;
  provider: string;
  systemRole?: string;
  toolManifestMap?: Record<string, ToolManifest>;
  topicId?: string;
  userId: string;
  workspaceId?: string;
}

export interface CreateOperationResult {
  autoStarted: boolean;
  operationId: string;
  status: AgentState['status'];
}

export interface ExecuteStepParams {
  approvedToolCall?: ChatToolPayload;
  context?: AgentRuntimeContext;
  humanInput?: Record<string, any>;
  operationId: string;
  rejectionReason?: string;
  stepIndex?: number;
}

export interface ExecuteStepResult {
  nextContext?: AgentRuntimeContext;
  nextStepScheduled: boolean;
  operationId: string;
  state: AgentState;
  stepIndex: number;
  success: boolean;
}

export interface OperationStatusResult {
  cost?: AgentState['cost'];
  error?: AgentState['error'];
  messages: any[];
  operationId: string;
  status: AgentState['status'];
  stepCount: number;
  usage?: AgentState['usage'];
}
