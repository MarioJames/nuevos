import { KnowledgeBaseIdentifier, KnowledgeBaseManifest } from '@nuevos/builtin-tool-knowledge-base';
import { type ChatToolPayload } from '@nuevos/types';
import { detectTruncatedJSON, safeParseJSON } from '@nuevos/utils';
import debug from 'debug';

import { getServerRuntime, hasServerRuntime } from './serverRuntimes';
import { type IToolExecutor, type ToolExecutionContext, type ToolExecutionResult } from './types';

const log = debug('nuevos-server:builtin-tools-executor');

const BUILTIN_MANIFESTS: Record<string, typeof KnowledgeBaseManifest> = {
  [KnowledgeBaseIdentifier]: KnowledgeBaseManifest,
};

const getRequiredParams = (
  identifier: string,
  apiName: string,
  context: ToolExecutionContext,
): string[] => {
  const manifest = context.toolManifestMap?.[identifier] ?? BUILTIN_MANIFESTS[identifier];
  const required = manifest?.api?.find((api) => api.name === apiName)?.parameters?.required;
  return Array.isArray(required) ? required : [];
};

const collectRuntimeApiNames = (runtime: Record<string, any>): string[] => {
  const names = new Set<string>();
  for (
    let cur: object | null = runtime;
    cur && cur !== Object.prototype;
    cur = Object.getPrototypeOf(cur)
  ) {
    for (const key of Object.getOwnPropertyNames(cur)) {
      if (key !== 'constructor' && typeof runtime[key] === 'function') names.add(key);
    }
  }
  return [...names];
};

export class BuiltinToolsExecutor implements IToolExecutor {
  async execute(
    payload: ChatToolPayload,
    context: ToolExecutionContext,
  ): Promise<ToolExecutionResult> {
    const { identifier, apiName, arguments: argsStr } = payload;

    if (!argsStr?.trim()) {
      const required = getRequiredParams(identifier, apiName, context);
      if (required.length > 0) {
        const message = `The tool call arrived with empty arguments. Required parameters: ${required.join(', ')}.`;
        return {
          content: message,
          error: { code: 'EMPTY_ARGUMENTS', message },
          success: false,
        };
      }
    }

    const parsed = safeParseJSON(argsStr);
    if (parsed === undefined && argsStr?.trim()) {
      const truncationReason = detectTruncatedJSON(argsStr);
      const explanation = truncationReason
        ? `Tool call arguments JSON appears to be truncated (${truncationReason}).`
        : 'Tool call arguments string is not valid JSON.';
      return {
        content: `${explanation}

Received arguments:
${argsStr}`,
        error: {
          code: truncationReason ? 'TRUNCATED_ARGUMENTS' : 'INVALID_JSON_ARGUMENTS',
          message: explanation,
        },
        success: false,
      };
    }

    const args = parsed || {};

    if (!hasServerRuntime(identifier)) {
      const message = `Builtin tool "${identifier}" is not registered`;
      return {
        content: message,
        error: { code: 'TOOL_NOT_FOUND', message },
        success: false,
      };
    }

    const runtime = await getServerRuntime(identifier, context);
    if (typeof runtime[apiName] !== 'function') {
      const availableApis = collectRuntimeApiNames(runtime);
      const message = `Builtin tool "${identifier}" has no API named "${apiName}". Available APIs: ${availableApis.join(', ')}.`;
      return {
        content: message,
        error: { code: 'UNKNOWN_API', message },
        success: false,
      };
    }

    try {
      log('Executing builtin tool %s:%s', identifier, apiName);
      return await runtime[apiName](args, context);
    } catch (e) {
      const error = e as Error;
      return { content: error.message, error, success: false };
    }
  }
}
