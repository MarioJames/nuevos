import type { A2uiActionPayload, A2uiSurfaceRecord } from '@lobehub/a2ui';
import { actionToMessage } from '@lobehub/a2ui/action';

/** What a card action becomes: the input of the chat.block slot's useBlockAction. */
export interface BlockActionInput {
  action: string;
  callId: string;
  message: string;
  payload?: Record<string, unknown>;
  runId: string;
}

const isObject = (value: unknown): value is Record<string, unknown> =>
  typeof value === 'object' && value !== null && !Array.isArray(value);

/**
 * The surface carried by a render tool result, or undefined when the call
 * failed or its result is not a well-formed surface.
 */
export function parseSurfaceRecord(result: string): A2uiSurfaceRecord | undefined {
  try {
    const parsed: unknown = JSON.parse(result);
    if (!isObject(parsed) || !isObject(parsed.surface)) return undefined;
    const surface = parsed.surface;
    const { catalogId, fallback, operations, surfaceId, version } = surface;
    if (
      typeof surfaceId !== 'string' ||
      typeof catalogId !== 'string' ||
      typeof version !== 'string' ||
      typeof fallback !== 'string' ||
      !Array.isArray(operations) ||
      operations.length === 0
    ) {
      return undefined;
    }
    const record: A2uiSurfaceRecord = {
      catalogId,
      fallback,
      operations: operations as A2uiSurfaceRecord['operations'],
      surfaceId,
      version,
    };
    if (typeof surface.title === 'string') record.title = surface.title;
    if (typeof surface.presentation === 'string') record.presentation = surface.presentation as A2uiSurfaceRecord['presentation'];
    if (isObject(surface.state)) record.state = surface.state as unknown as A2uiSurfaceRecord['state'];
    return record;
  } catch {
    return undefined;
  }
}

/** The action a card sent, ready for useBlockAction: its message is the A2UI message for the Agent. */
export function toBlockActionInput(action: A2uiActionPayload, surface: A2uiSurfaceRecord, runId: string, callId: string): BlockActionInput {
  return {
    action: action.name,
    callId,
    message: actionToMessage(action, surface),
    payload: {
      context: action.context,
      sourceComponentId: action.sourceComponentId,
      surfaceId: action.surfaceId,
    },
    runId,
  };
}
