import { DEFAULT_AGENT_CONFIG } from '@nuevos/const';
import { type AgentPluginEntry, type NuevosAgentConfig, resolveToolMode } from '@nuevos/types';
import { cleanObject, merge } from '@nuevos/utils';
import { isRecord } from '@nuevos/utils/object';
import type { PartialDeep } from 'type-fest';

import type { NewAgent } from '../schemas';

/** Seed the picker's on-demand choices once, when creating an ordinary agent. */
export const getNewAgentPlugins = (
  config: Pick<
    NewAgent,
    'agencyConfig' | 'chatConfig' | 'marketIdentifier' | 'params' | 'plugins' | 'virtual'
  >,
): AgentPluginEntry[] | null | undefined => {
  if (
    config.plugins !== undefined ||
    config.virtual ||
    config.marketIdentifier ||
    (isRecord(config.params) && config.params.forkedFromIdentifier) ||
    config.agencyConfig?.heterogeneousProvider ||
    resolveToolMode(config.chatConfig) !== 'agent'
  )
    return config.plugins;

  return [
    { identifier: 'nuevos-image-generation', mode: 'auto' },
    { identifier: 'nuevos-video-generation', mode: 'auto' },
    { identifier: 'nuevos-agent-documents', mode: 'auto' },
    { identifier: 'nuevos-agent', mode: 'auto' },
  ];
};

/** Shared by AgentService and execution snapshots: system → server → account → personal → Agent. */
export const mergeAgentDefaultConfig = (
  agent: Record<string, unknown>,
  options: {
    /** Account-level defaults (personal scope only), applied below the user's own defaults. */
    accountDefault?: PartialDeep<NuevosAgentConfig>;
    serverDefault?: PartialDeep<NuevosAgentConfig>;
    userDefault?: unknown;
    workspaceId?: string | null;
  },
): NuevosAgentConfig => {
  const base = merge(DEFAULT_AGENT_CONFIG, options.serverDefault ?? {});
  // Shared Agents must never inherit the requesting member's personal or account defaults.
  if (options.workspaceId) return merge(base, cleanObject(agent));

  const userConfig =
    (options.userDefault as { config?: PartialDeep<NuevosAgentConfig> } | undefined)?.config ?? {};
  return merge(merge(merge(base, options.accountDefault ?? {}), userConfig), cleanObject(agent));
};
