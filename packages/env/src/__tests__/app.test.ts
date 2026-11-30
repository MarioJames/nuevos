import { afterEach, describe, expect, it, vi } from 'vitest';

import { getAppConfig } from '../app';

describe('getAppConfig', () => {
  afterEach(() => vi.unstubAllEnvs());

  it('uses the standalone listener port for local callbacks', () => {
    vi.stubEnv('APP_URL', '');
    vi.stubEnv('PORT', '8080');
    vi.stubEnv('HONO_PORT', '3019');
    expect(getAppConfig().APP_URL).toBe('http://localhost:3019');
  });

  it('honors an explicit endpoint and opts in to queue execution', () => {
    vi.stubEnv('APP_URL', 'https://runtime.example.com');
    vi.stubEnv('AGENT_RUNTIME_MODE', 'queue');
    expect(getAppConfig()).toMatchObject({
      APP_URL: 'https://runtime.example.com',
      enableQueueAgentRuntime: true,
    });
  });
});
