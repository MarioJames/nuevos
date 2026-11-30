import { afterEach, describe, expect, it, vi } from 'vitest';

import { AgentStateManager } from '../AgentStateManager';
import { createAgentStateManager, createStreamEventManager, isRedisAvailable } from '../factory';
import { inMemoryAgentStateManager } from '../InMemoryAgentStateManager';
import { inMemoryStreamEventManager } from '../InMemoryStreamEventManager';
import { getAgentRuntimeRedisClient } from '../redis';
import { StreamEventManager } from '../StreamEventManager';

vi.mock('../redis', () => ({ getAgentRuntimeRedisClient: vi.fn(() => null) }));

describe('AgentRuntime factory', () => {
  afterEach(() => vi.mocked(getAgentRuntimeRedisClient).mockReset());

  it('shares operation state and events between callers without Redis', () => {
    expect(isRedisAvailable()).toBe(false);
    expect(createAgentStateManager()).toBe(inMemoryAgentStateManager);
    expect(createStreamEventManager()).toBe(inMemoryStreamEventManager);
  });

  it('uses Redis state and streams when a connection is configured', () => {
    vi.mocked(getAgentRuntimeRedisClient).mockReturnValue(
      {} as NonNullable<ReturnType<typeof getAgentRuntimeRedisClient>>,
    );
    expect(isRedisAvailable()).toBe(true);
    expect(createAgentStateManager()).toBeInstanceOf(AgentStateManager);
    expect(createStreamEventManager()).toBeInstanceOf(StreamEventManager);
  });
});
