import type { ToolExecutionContext } from '../types';
import { knowledgeBaseRuntime } from './knowledgeBase';
import type { ServerRuntimeFactory, ServerRuntimeRegistration } from './types';

const serverRuntimeFactories = new Map<string, ServerRuntimeFactory>();

export const registerServerRuntime = (runtime: ServerRuntimeRegistration) => {
  serverRuntimeFactories.set(runtime.identifier, runtime.factory);
};

export const registerServerRuntimes = (runtimes: ServerRuntimeRegistration[]) => {
  for (const runtime of runtimes) {
    registerServerRuntime(runtime);
  }
};

// Default built-in server runtimes: Knowledge Base (RAG)
registerServerRuntimes([knowledgeBaseRuntime]);

export const getServerRuntime = (
  identifier: string,
  context: ToolExecutionContext,
): any | Promise<any> => {
  const factory = serverRuntimeFactories.get(identifier);
  return factory?.(context);
};

export const hasServerRuntime = (identifier: string): boolean => {
  return serverRuntimeFactories.has(identifier);
};

export const getServerRuntimeIdentifiers = (): string[] => {
  return Array.from(serverRuntimeFactories.keys());
};
