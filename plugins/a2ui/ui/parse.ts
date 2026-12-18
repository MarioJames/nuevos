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

const setOwn = (target: Record<string, unknown>, key: string, value: unknown) => {
  // defineProperty (not assignment) so a "__proto__" key stays an inert own
  // property instead of mutating the prototype.
  Object.defineProperty(target, key, { configurable: true, enumerable: true, value, writable: true });
};

const cloneValue = (value: unknown): unknown => {
  if (Array.isArray(value)) return value.map((item) => cloneValue(item));
  if (!isObject(value)) return value;
  const out: Record<string, unknown> = {};
  for (const [key, item] of Object.entries(value)) setOwn(out, key, cloneValue(item));
  return out;
};

const cloneRecord = (value: Record<string, unknown>): Record<string, unknown> =>
  cloneValue(value) as Record<string, unknown>;

/**
 * Recursively merge patch into base: plain objects merge key by key, every
 * other patch value (including arrays) replaces the base value. Neither
 * input is mutated.
 */
export function mergeDataModelPatch(base: Record<string, unknown>, patch: Record<string, unknown>): Record<string, unknown> {
  const out: Record<string, unknown> = {};
  if (isObject(base)) {
    for (const [key, value] of Object.entries(base)) setOwn(out, key, cloneValue(value));
  }
  if (!isObject(patch)) return out;
  for (const [key, value] of Object.entries(patch)) {
    const existing = Object.hasOwn(out, key) ? out[key] : undefined;
    if (isObject(existing) && isObject(value)) {
      setOwn(out, key, mergeDataModelPatch(existing, value));
    } else {
      setOwn(out, key, cloneValue(value));
    }
  }
  return out;
}

const FORBIDDEN_PATH_KEYS = new Set(['__proto__', 'constructor', 'prototype']);
const ARRAY_INDEX_RE = /^(0|[1-9]\d*)$/;
const unescapeSegment = (segment: string) => segment.replace(/~1/g, '/').replace(/~0/g, '~');

/** Sets value at a JSON-pointer-like path, creating containers as needed (mirrors the A2UI processor). */
const setAtPath = (model: Record<string, unknown>, segments: string[], value: unknown) => {
  let current: unknown = model;
  for (let i = 0; i < segments.length - 1; i++) {
    const segment = segments[i];
    const wantArray = ARRAY_INDEX_RE.test(segments[i + 1]);
    if (Array.isArray(current)) {
      if (!ARRAY_INDEX_RE.test(segment)) return;
      const index = Number(segment);
      if (!isObject(current[index]) && !Array.isArray(current[index])) current[index] = wantArray ? [] : {};
      current = current[index];
    } else if (isObject(current)) {
      if (FORBIDDEN_PATH_KEYS.has(segment)) return;
      if (!Object.hasOwn(current, segment) || (!isObject(current[segment]) && !Array.isArray(current[segment]))) {
        setOwn(current, segment, wantArray ? [] : {});
      }
      current = current[segment];
    } else {
      return;
    }
  }
  const last = segments[segments.length - 1];
  if (Array.isArray(current)) {
    if (!ARRAY_INDEX_RE.test(last)) return;
    current[Number(last)] = cloneValue(value);
  } else if (isObject(current)) {
    if (FORBIDDEN_PATH_KEYS.has(last)) return;
    setOwn(current, last, cloneValue(value));
  }
};

/**
 * The data model a card starts with, folded from its initial updateDataModel
 * operations in order: a root ("/" or missing path) object value replaces
 * the model, and a "/key" path sets that key — the same set semantics the
 * A2UI MessageProcessor replays. Folding these first keeps a later
 * incremental patch from wiping sibling keys when the merged model is
 * passed to HostedSurface as a root replacement.
 */
export function extractInitialDataModel(record: A2uiSurfaceRecord): Record<string, unknown> {
  let model: Record<string, unknown> = {};
  if (!record || !Array.isArray(record.operations)) return model;
  for (const operation of record.operations) {
    if (!isObject(operation)) continue;
    const update = operation.updateDataModel;
    if (!isObject(update) || !('value' in update)) continue;
    const path = typeof update.path === 'string' ? update.path : '/';
    const value = update.value;
    if (path === '' || path === '/') {
      if (isObject(value)) model = cloneRecord(value);
      else if (value === null) model = {};
      continue;
    }
    if (!path.startsWith('/')) continue;
    const segments = path.slice(1).split('/').map(unescapeSegment);
    if (segments.length > 0) setAtPath(model, segments, value);
  }
  return model;
}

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
