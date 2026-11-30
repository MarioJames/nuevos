import type {
  AgentInitErrorPayload,
  ChatCompletionErrorPayload,
  CreateImageErrorPayload,
  CreateVideoErrorPayload,
} from '../types';
import type { AgentRuntimeErrorCode } from '../types/error';

export const AgentRuntimeError = {
  chat: (error: ChatCompletionErrorPayload): ChatCompletionErrorPayload => error,
  createError: (
    errorType: AgentRuntimeErrorCode | string | number,
    error?: any,
  ): AgentInitErrorPayload => ({ error, errorType }),
  createImage: (error: CreateImageErrorPayload): CreateImageErrorPayload => error,
  createVideo: (error: CreateVideoErrorPayload): CreateVideoErrorPayload => error,
};
