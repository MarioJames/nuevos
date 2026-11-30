import debug from 'debug';

import { AgentStateManager } from './AgentStateManager';
import { inMemoryAgentStateManager } from './InMemoryAgentStateManager';
import { inMemoryStreamEventManager } from './InMemoryStreamEventManager';
import { getAgentRuntimeRedisClient } from './redis';
import { StreamEventManager } from './StreamEventManager';
import { type IAgentStateManager, type IStreamEventManager } from './types';

const log = debug('nuevos-server:agent-runtime:factory');

export const isRedisAvailable = (): boolean => {
  return getAgentRuntimeRedisClient() !== null;
};

export const createAgentStateManager = (): IAgentStateManager => {
  const redisClient = getAgentRuntimeRedisClient();

  if (redisClient) {
    log('Using Redis-backed AgentStateManager');
    return new AgentStateManager();
  }

  log('Using InMemoryAgentStateManager (Redis unavailable)');
  return inMemoryAgentStateManager;
};

export interface CreateStreamEventManagerOptions {
  enableGateway?: boolean;
}

export const createStreamEventManager = (
  _options?: CreateStreamEventManagerOptions,
): IStreamEventManager => {
  const redisClient = getAgentRuntimeRedisClient();

  if (redisClient) {
    log('Using Redis-backed StreamEventManager');
    return new StreamEventManager();
  }

  log('Using InMemoryStreamEventManager (Redis unavailable)');
  return inMemoryStreamEventManager;
};
