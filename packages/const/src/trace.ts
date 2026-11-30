import type { TraceNameMap } from '@nuevos/types';

export const NUEVOS_CHAT_TRACE_HEADER = 'X-nuevos-trace';
export const NUEVOS_CHAT_TRACE_ID = 'X-nuevos-chat-trace-id';
export const NUEVOS_CHAT_OBSERVATION_ID = 'X-nuevos-observation-id';

export interface TracePayload {
  /**
   * if user allow to trace
   */
  enabled?: boolean;
  observationId?: string;
  /**
   * chat session: agentId or groupId
   */
  sessionId?: string;
  tags?: string[];
  /**
   * chat topicId
   */
  topicId?: string;
  traceId?: string;
  traceName?: TraceNameMap;
  /**
   * user uuid
   */
  userId?: string;
}
